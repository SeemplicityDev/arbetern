// Package aws wraps the subset of AWS APIs arbetern needs: Cost Explorer,
// S3, and Athena. Cost Explorer and Athena sign with the static keys passed to
// NewClient, S3 with the default AWS SDK v2 chain (environment variables,
// shared config/credentials files, EKS IRSA / EC2 IMDS), which is also what
// all three use when there are no keys.
//
// Cost Explorer is a global service but its endpoint lives in us-east-1; the
// region passed to NewClient only selects where the SigV4 signer points its
// signature, not what the data describes. Cost data is account-wide.
package aws

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/athena"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/justmike1/arbetern/internal/ttlcache"
)

const (
	// DefaultRegion is where Cost Explorer is hosted. The SDK requires a
	// region even for global services; us-east-1 is the canonical choice.
	DefaultRegion = "us-east-1"

	// DefaultMetric is AmortizedCost, which spreads the up-front portion of
	// Reserved Instances and Savings Plans across the commitment term so a
	// daily cost report reflects the effective daily spend rather than a
	// $0 baseline punctuated by lumpy once-a-year charges. This is the
	// right default for any account that uses RIs or SPs. Callers can
	// still pick UnblendedCost (what the console shows by default),
	// BlendedCost, NetAmortizedCost, NetUnblendedCost, or UsageQuantity
	// via the `metric` argument.
	DefaultMetric = "AmortizedCost"

	// MaxDays caps single-call time windows to avoid surprising Cost
	// Explorer charges (each API call costs $0.01). 90 days is plenty
	// for weekly / monthly trend analysis.
	MaxDays = 90

	dimensionsTTL       = 10 * time.Minute
	maxCachedDimensions = 64
)

// Client wraps the AWS SDK clients arbetern uses (Cost Explorer, S3 and
// Athena). The Cost Explorer client is signed for a single region (us-east-1
// by default); S3 and Athena are genuinely regional, so their clients are
// built lazily per region (see s3.go, athena.go).
type Client struct {
	ce     *costexplorer.Client
	cfg    awsv2.Config
	s3cfg  awsv2.Config // the pod's own identity: buckets live in its account, cost data in the keys' one
	region string

	dimensions *ttlcache.Keyed[dimensionQuery, []string] // every lookup is billed

	// athenaMu guards the lazily-populated Athena clients. Athena is regional
	// and every call names its own region, so clients are cached per region
	// rather than fixed at construction (see athena.go).
	athenaMu      sync.Mutex
	athenaClients map[string]*athena.Client // region -> Athena client

	// s3mu guards the lazily-populated S3 maps. S3 is regional: an object
	// must be addressed through a client signed for the bucket's region, so
	// we cache one client per region and remember each bucket's region.
	s3mu          sync.Mutex
	s3Clients     map[string]*s3.Client // region -> S3 client
	bucketRegions map[string]string     // bucket -> region
	protected     map[string]bool
}

// Protect puts a bucket out of reach of every S3 call and Athena result location this client makes. Call it before serving.
func (c *Client) Protect(bucket string) {
	if bucket = strings.TrimSpace(bucket); bucket == "" {
		return
	}
	c.s3mu.Lock()
	defer c.s3mu.Unlock()
	if c.protected == nil {
		c.protected = map[string]bool{}
	}
	c.protected[bucket] = true
}

func (c *Client) refused(bucket string) error {
	c.s3mu.Lock()
	defer c.s3mu.Unlock()
	if c.protected[bucket] {
		return fmt.Errorf("bucket %s holds this deployment's own state and is not reachable through the tools", bucket)
	}
	return nil
}

// Keys are static credentials for Cost Explorer and Athena; without both an access key and a secret they use the default chain too.
type Keys struct {
	AccessKeyID, SecretAccessKey, SessionToken string
}

// NewClient creates an AWS client whose Cost Explorer and Athena calls are
// signed with keys, and whose S3 calls (and all calls, when keys is empty)
// use the default credential chain. region controls where Cost Explorer
// calls are signed (not where data comes from); pass "" for the default
// us-east-1. A non-nil Client means credentials resolved, but the first API
// call is still the real health check.
func NewClient(ctx context.Context, region string, keys Keys) (*Client, error) {
	if region == "" {
		region = DefaultRegion
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	s3cfg := cfg
	if keys.AccessKeyID != "" && keys.SecretAccessKey != "" {
		cfg, err = config.LoadDefaultConfig(ctx, config.WithRegion(region), config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(keys.AccessKeyID, keys.SecretAccessKey, keys.SessionToken)))
		if err != nil {
			return nil, fmt.Errorf("load AWS config: %w", err)
		}
	}
	// Probe credentials so callers immediately know whether IRSA / env
	// creds are actually usable, rather than failing on the first tool
	// call several minutes later.
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		return nil, fmt.Errorf("resolve AWS credentials: %w", err)
	}
	c := &Client{
		ce:            costexplorer.NewFromConfig(cfg),
		cfg:           cfg,
		s3cfg:         s3cfg,
		region:        region,
		athenaClients: make(map[string]*athena.Client),
		s3Clients:     make(map[string]*s3.Client),
		bucketRegions: make(map[string]string),
	}
	c.dimensions = ttlcache.NewKeyed(dimensionsTTL, maxCachedDimensions, c.fetchDimension)
	return c, nil
}

// Region returns the region used for signing Cost Explorer calls.
func (c *Client) Region() string { return c.region }

// Cost & usage

// CostAndUsageOpts are the arguments for GetCostAndUsage. All fields are
// optional; see defaults in GetCostAndUsage.
type CostAndUsageOpts struct {
	Start         string // YYYY-MM-DD, inclusive. Defaults to 8 days ago.
	End           string // YYYY-MM-DD, exclusive. Defaults to today.
	Granularity   string // DAILY (default), MONTHLY, or HOURLY.
	Metric        string // UnblendedCost (default), BlendedCost, AmortizedCost, NetUnblendedCost, NetAmortizedCost, UsageQuantity.
	GroupBy       string // "" (no grouping), SERVICE, LINKED_ACCOUNT, LEGAL_ENTITY_NAME, REGION, USAGE_TYPE, INSTANCE_TYPE, OPERATION, PURCHASE_TYPE, RECORD_TYPE, AVAILABILITY_ZONE, PLATFORM, TENANCY, DATABASE_ENGINE.
	GroupBy2      string // Optional second grouping dimension; requires GroupBy. Group keys become "<GroupBy value> | <GroupBy2 value>".
	ServiceFilter string // Exact AWS service name to filter to (e.g. "Amazon Elastic Compute Cloud - Compute"). Case-sensitive.
	// ExcludeChargeTypes restricts results to exclude rows whose RECORD_TYPE
	// matches any of these values. Mirrors the console's default "Charge type"
	// filter, where Credit, "Solution Provider Program Discount", Tax, and
	// Refund are excluded from cost reporting. Values are matched
	// case-sensitively against Cost Explorer's RECORD_TYPE dimension.
	ExcludeChargeTypes []string
	// ExcludeServices drops any SERVICE whose name CONTAINS one of these
	// substrings (case-insensitive). Cost Explorer's Dimensions filter only
	// supports exact EQUALS, so GetCostAndUsage first resolves the matching
	// exact service names via GetDimensionValues over the same window and
	// then excludes them server-side. Use this to drop lumpy services (e.g.
	// "Databricks" Marketplace commitments) from totals, group breakdowns,
	// and forecasts without post-filtering in the caller.
	ExcludeServices []string
	// IncludeUsageTypes keeps only USAGE_TYPE values containing one of these
	// substrings (case-insensitive), resolved to exact values like ExcludeServices.
	IncludeUsageTypes []string
	ExcludeAccounts   []string // LINKED_ACCOUNT ids removed server-side.
	AllGroups         bool     // list every group per period in FormatCostAndUsage instead of the top 10 (top 50 with GroupBy2).
}

// CostPeriod is one granule (day, month, etc.) of cost data.
type CostPeriod struct {
	Start  string             `json:"start"`
	End    string             `json:"end"`
	Total  float64            `json:"total"`
	Unit   string             `json:"unit"`
	Groups map[string]float64 `json:"groups,omitempty"` // key: group key (service name, account id, region, etc.); empty if no grouping.
}

// CostAndUsageResult is the flattened response from Cost Explorer.
type CostAndUsageResult struct {
	Granularity string       `json:"granularity"`
	Metric      string       `json:"metric"`
	GroupBy     string       `json:"group_by,omitempty"`
	Start       string       `json:"start"`
	End         string       `json:"end"`
	Periods     []CostPeriod `json:"periods"`
	GroupLimit  int          `json:"-"` // groups shown per period by FormatCostAndUsage; <=0 shows all.
}

// GetCostAndUsage queries Cost Explorer for per-period cost and returns a
// flattened result suitable for LLM consumption. Defaults: daily granularity,
// AmortizedCost metric, last 8 days (so workflows running on morning UTC
// get 7 full previous days + today-in-progress), no grouping.
func (c *Client) GetCostAndUsage(ctx context.Context, opts CostAndUsageOpts) (*CostAndUsageResult, error) {
	start, end, err := resolveDateRange(opts.Start, opts.End, 8)
	if err != nil {
		return nil, err
	}
	gran := strings.ToUpper(strings.TrimSpace(opts.Granularity))
	if gran == "" {
		gran = "DAILY"
	}
	switch gran {
	case "DAILY", "MONTHLY", "HOURLY":
	default:
		return nil, fmt.Errorf("invalid granularity %q (want DAILY, MONTHLY, HOURLY)", opts.Granularity)
	}
	metric := strings.TrimSpace(opts.Metric)
	if metric == "" {
		metric = DefaultMetric
	}
	validMetrics := map[string]bool{
		"UnblendedCost": true, "BlendedCost": true,
		"AmortizedCost": true, "NetAmortizedCost": true,
		"NetUnblendedCost": true, "UsageQuantity": true,
	}
	if !validMetrics[metric] {
		return nil, fmt.Errorf("invalid metric %q (want one of UnblendedCost, BlendedCost, AmortizedCost, NetAmortizedCost, NetUnblendedCost, UsageQuantity)", metric)
	}

	input := &costexplorer.GetCostAndUsageInput{
		TimePeriod: &cetypes.DateInterval{
			Start: awsv2.String(start),
			End:   awsv2.String(end),
		},
		Granularity: cetypes.Granularity(gran),
		Metrics:     []string{metric},
	}
	groupBy := strings.ToUpper(strings.TrimSpace(opts.GroupBy))
	groupBy2 := strings.ToUpper(strings.TrimSpace(opts.GroupBy2))
	if groupBy2 != "" && (groupBy == "" || groupBy2 == groupBy) {
		return nil, fmt.Errorf("group_by_2 %q needs a different group_by dimension", opts.GroupBy2)
	}
	for _, dim := range []string{groupBy, groupBy2} {
		if dim != "" {
			input.GroupBy = append(input.GroupBy, cetypes.GroupDefinition{
				Type: cetypes.GroupDefinitionTypeDimension,
				Key:  awsv2.String(dim),
			})
		}
	}
	var excludeServiceNames []string
	if len(opts.ExcludeServices) > 0 {
		excludeServiceNames, err = c.resolveServicesContaining(ctx, opts.ExcludeServices, start, end)
		if err != nil {
			return nil, err
		}
	}
	var includeUsageTypes []string
	if len(opts.IncludeUsageTypes) > 0 {
		includeUsageTypes, err = c.resolveDimensionContaining(ctx, "USAGE_TYPE", opts.IncludeUsageTypes, start, end)
		if err != nil {
			return nil, fmt.Errorf("resolve included usage types: %w", err)
		}
		if len(includeUsageTypes) == 0 {
			return nil, fmt.Errorf("no USAGE_TYPE in %s → %s contains any of %q, so the included cost is $0.00", start, end, opts.IncludeUsageTypes)
		}
	}
	if filter := buildCostFilter(opts.ServiceFilter, opts.ExcludeChargeTypes, excludeServiceNames, includeUsageTypes, opts.ExcludeAccounts); filter != nil {
		input.Filter = filter
	}

	var results []cetypes.ResultByTime
	for {
		out, err := c.ce.GetCostAndUsage(ctx, input)
		if err != nil {
			return nil, fmt.Errorf("GetCostAndUsage: %w", err)
		}
		results = append(results, out.ResultsByTime...)
		if awsv2.ToString(out.NextPageToken) == "" {
			break
		}
		input.NextPageToken = out.NextPageToken
	}

	result := &CostAndUsageResult{
		Granularity: gran,
		Metric:      metric,
		GroupBy:     groupBy,
		Start:       start,
		End:         end,
		Periods:     make([]CostPeriod, 0, len(results)),
		GroupLimit:  10,
	}
	if groupBy2 != "" {
		result.GroupBy = groupBy + ", " + groupBy2
		result.GroupLimit = 50
	}
	if len(includeUsageTypes) > 0 || opts.AllGroups {
		result.GroupLimit = 0
	}
	// Paginated responses repeat a period with the next slice of its groups.
	byStart := make(map[string]int)
	for _, r := range results {
		start := awsv2.ToString(r.TimePeriod.Start)
		idx, seen := byStart[start]
		if !seen {
			idx = len(result.Periods)
			byStart[start] = idx
			result.Periods = append(result.Periods, CostPeriod{Start: start, End: awsv2.ToString(r.TimePeriod.End)})
		}
		p := &result.Periods[idx]
		// Period total: prefer Total[metric]; if absent, sum Groups.
		if mv, ok := r.Total[metric]; ok && !seen {
			p.Total = parseAmount(awsv2.ToString(mv.Amount))
			p.Unit = awsv2.ToString(mv.Unit)
		}
		if len(r.Groups) > 0 {
			if p.Groups == nil {
				p.Groups = make(map[string]float64, len(r.Groups))
			}
			for _, g := range r.Groups {
				if len(g.Keys) == 0 {
					continue
				}
				key := strings.Join(g.Keys, " | ")
				if mv, ok := g.Metrics[metric]; ok {
					amt := parseAmount(awsv2.ToString(mv.Amount))
					p.Groups[key] += amt
					if p.Unit == "" {
						p.Unit = awsv2.ToString(mv.Unit)
					}
				}
			}
		}
	}
	for i := range result.Periods {
		p := &result.Periods[i]
		if p.Total == 0 {
			for _, v := range p.Groups {
				p.Total += v
			}
		}
	}
	return result, nil
}

// Cost forecast

// ForecastOpts configures GetCostForecast.
type ForecastOpts struct {
	Start       string // YYYY-MM-DD, inclusive. Defaults to tomorrow.
	End         string // YYYY-MM-DD, exclusive. Defaults to 30 days from now.
	Granularity string // DAILY (default) or MONTHLY.
	Metric      string // UnblendedCost (default), BlendedCost, AmortizedCost, NetUnblendedCost, NetAmortizedCost, UsageQuantity.
	// ExcludeChargeTypes mirrors CostAndUsageOpts.ExcludeChargeTypes — RECORD_TYPE
	// values to exclude from the forecast input. Matches the console's default
	// "Charge type" filter (Credit, Solution Provider Program Discount, Tax,
	// Refund) when those are passed.
	ExcludeChargeTypes []string
	// ExcludeServices mirrors CostAndUsageOpts.ExcludeServices — SERVICE name
	// substrings (case-insensitive) to drop from the forecast. The matching
	// exact service names are resolved via GetDimensionValues over a recent
	// settled window (forecasts run on future dates that have no dimension
	// values yet) and excluded from the projection server-side.
	ExcludeServices []string
}

// ForecastResult is the flattened forecast response.
type ForecastResult struct {
	Granularity string       `json:"granularity"`
	Metric      string       `json:"metric"`
	Start       string       `json:"start"`
	End         string       `json:"end"`
	Total       float64      `json:"total"`
	Unit        string       `json:"unit"`
	Periods     []CostPeriod `json:"periods"`
}

// GetCostForecast projects spend forward. Cost Explorer itself requires the
// start date to be >= today and <= 12 months from now; we default to
// tomorrow→+30 days which matches the console's "next month" view.
func (c *Client) GetCostForecast(ctx context.Context, opts ForecastOpts) (*ForecastResult, error) {
	today := time.Now().UTC()
	start := opts.Start
	if start == "" {
		start = today.AddDate(0, 0, 1).Format("2006-01-02")
	}
	end := opts.End
	if end == "" {
		end = today.AddDate(0, 0, 31).Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", start); err != nil {
		return nil, fmt.Errorf("invalid start %q (want YYYY-MM-DD)", start)
	}
	if _, err := time.Parse("2006-01-02", end); err != nil {
		return nil, fmt.Errorf("invalid end %q (want YYYY-MM-DD)", end)
	}
	gran := strings.ToUpper(strings.TrimSpace(opts.Granularity))
	if gran == "" {
		gran = "DAILY"
	}
	if gran != "DAILY" && gran != "MONTHLY" {
		return nil, fmt.Errorf("forecast granularity must be DAILY or MONTHLY")
	}
	metric := strings.TrimSpace(opts.Metric)
	if metric == "" {
		metric = DefaultMetric
	}
	// Cost Explorer's GetCostForecast uses a DIFFERENT metric enum than
	// GetCostAndUsage: UPPER_SNAKE_CASE (AMORTIZED_COST) rather than
	// CamelCase (AmortizedCost). Translate the familiar CamelCase form
	// callers already use for GetCostAndUsage so the tool surface stays
	// consistent.
	forecastMetric, err := toForecastMetric(metric)
	if err != nil {
		return nil, err
	}

	// Forecast windows are in the future, where the SERVICE dimension has
	// no values yet, so resolve the exact names to exclude over the last
	// 30 settled days (today exclusive) instead of the forecast window.
	var excludeServiceNames []string
	if len(opts.ExcludeServices) > 0 {
		nameStart := today.AddDate(0, 0, -30).Format("2006-01-02")
		nameEnd := today.Format("2006-01-02")
		excludeServiceNames, err = c.resolveServicesContaining(ctx, opts.ExcludeServices, nameStart, nameEnd)
		if err != nil {
			return nil, err
		}
	}

	in := &costexplorer.GetCostForecastInput{
		TimePeriod: &cetypes.DateInterval{
			Start: awsv2.String(start),
			End:   awsv2.String(end),
		},
		Granularity: cetypes.Granularity(gran),
		Metric:      forecastMetric,
	}
	if filter := buildCostFilter("", opts.ExcludeChargeTypes, excludeServiceNames, nil, nil); filter != nil {
		in.Filter = filter
	}
	out, err := c.ce.GetCostForecast(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("GetCostForecast: %w", err)
	}
	result := &ForecastResult{
		Granularity: gran,
		Metric:      metric,
		Start:       start,
		End:         end,
	}
	if out.Total != nil {
		result.Total = parseAmount(awsv2.ToString(out.Total.Amount))
		result.Unit = awsv2.ToString(out.Total.Unit)
	}
	for _, f := range out.ForecastResultsByTime {
		p := CostPeriod{
			Start: awsv2.ToString(f.TimePeriod.Start),
			End:   awsv2.ToString(f.TimePeriod.End),
			Total: parseAmount(awsv2.ToString(f.MeanValue)),
			Unit:  result.Unit,
		}
		result.Periods = append(result.Periods, p)
	}
	return result, nil
}

// Dimension values (enumerate services, accounts, regions, ...)

// DimensionValuesOpts configures GetDimensionValues.
type DimensionValuesOpts struct {
	Dimension string // required: SERVICE, LINKED_ACCOUNT, REGION, USAGE_TYPE, ... (see GroupBy enum).
	Start     string // YYYY-MM-DD inclusive. Defaults to 30 days ago.
	End       string // YYYY-MM-DD exclusive. Defaults to today.
	Search    string // Optional prefix filter. Empty returns all values for the window.
}

// DimensionValuesResult is the flattened response.
type DimensionValuesResult struct {
	Dimension string   `json:"dimension"`
	Start     string   `json:"start"`
	End       string   `json:"end"`
	Values    []string `json:"values"`
}

// GetDimensionValues enumerates values for a Cost Explorer dimension within
// the time window. Useful for discovering the exact service name strings
// (which are long and finicky — e.g. "Amazon Elastic Compute Cloud -
// Compute") before filtering GetCostAndUsage.
func (c *Client) GetDimensionValues(ctx context.Context, opts DimensionValuesOpts) (*DimensionValuesResult, error) {
	dim := strings.ToUpper(strings.TrimSpace(opts.Dimension))
	if dim == "" {
		return nil, fmt.Errorf("dimension is required (e.g. SERVICE, LINKED_ACCOUNT, REGION)")
	}
	start, end, err := resolveDateRange(opts.Start, opts.End, 30)
	if err != nil {
		return nil, err
	}
	values, err := c.dimensions.Get(ctx, dimensionQuery{dimension: dim, search: strings.TrimSpace(opts.Search), start: start, end: end})
	if err != nil {
		return nil, err
	}
	return &DimensionValuesResult{Dimension: dim, Start: start, End: end, Values: values}, nil
}

type dimensionQuery struct{ dimension, search, start, end string }

func (c *Client) fetchDimension(ctx context.Context, q dimensionQuery) ([]string, error) {
	in := &costexplorer.GetDimensionValuesInput{
		Dimension: cetypes.Dimension(q.dimension),
		TimePeriod: &cetypes.DateInterval{
			Start: awsv2.String(q.start),
			End:   awsv2.String(q.end),
		},
	}
	if q.search != "" {
		in.SearchString = awsv2.String(q.search)
	}
	var values []string
	for {
		out, err := c.ce.GetDimensionValues(ctx, in)
		if err != nil {
			return nil, fmt.Errorf("GetDimensionValues: %w", err)
		}
		for _, dv := range out.DimensionValues {
			if v := awsv2.ToString(dv.Value); v != "" {
				values = append(values, v)
			}
		}
		if awsv2.ToString(out.NextPageToken) == "" {
			break
		}
		in.NextPageToken = out.NextPageToken
	}
	sort.Strings(values)
	return values, nil
}

// Helpers

// resolveDateRange fills missing start/end with sensible defaults (last
// `defaultDays` days ending today, exclusive-end). Validates format and the
// MaxDays ceiling.
func resolveDateRange(start, end string, defaultDays int) (string, string, error) {
	today := time.Now().UTC()
	if end == "" {
		end = today.Format("2006-01-02")
	}
	if start == "" {
		start = today.AddDate(0, 0, -defaultDays).Format("2006-01-02")
	}
	startT, err := time.Parse("2006-01-02", start)
	if err != nil {
		return "", "", fmt.Errorf("invalid start %q (want YYYY-MM-DD)", start)
	}
	endT, err := time.Parse("2006-01-02", end)
	if err != nil {
		return "", "", fmt.Errorf("invalid end %q (want YYYY-MM-DD)", end)
	}
	if !startT.Before(endT) {
		return "", "", fmt.Errorf("start (%s) must be before end (%s); Cost Explorer end is exclusive", start, end)
	}
	if endT.Sub(startT).Hours()/24 > float64(MaxDays) {
		return "", "", fmt.Errorf("time range exceeds %d days — split into smaller chunks to limit Cost Explorer API spend", MaxDays)
	}
	return start, end, nil
}

// parseAmount safely parses a Cost Explorer amount string, returning 0 on
// any error. Cost Explorer returns amounts as decimal strings ("1234.56").
func parseAmount(s string) float64 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

// buildCostFilter assembles a Cost Explorer filter Expression that
// optionally pins to a single SERVICE, excludes a set of RECORD_TYPE
// (charge type) values, and/or excludes a set of exact SERVICE names.
// Returns nil when no constraint is set.
//
// Cost Explorer requires Expression.And to contain at least two children;
// when only one constraint applies it must live at the top level. Charge-type
// exclusion is expressed as Not { Dimensions { RECORD_TYPE in [...] } } so
// that any row matching one of the listed types is dropped (mirrors the
// console's "Charge type" filter where Credit, Refund, Tax, and Solution
// Provider Program Discount are excluded by default). Service exclusion is
// expressed the same way against the SERVICE dimension using the exact
// names resolved by resolveServicesContaining. includeUsageTypes, when set,
// keeps only those exact USAGE_TYPE values; excludeAccounts drops those
// LINKED_ACCOUNT ids.
func buildCostFilter(serviceFilter string, excludeChargeTypes, excludeServiceNames, includeUsageTypes, excludeAccounts []string) *cetypes.Expression {
	var parts []cetypes.Expression
	if sf := strings.TrimSpace(serviceFilter); sf != "" {
		parts = append(parts, cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:    cetypes.DimensionService,
				Values: []string{sf},
			},
		})
	}
	cleaned := make([]string, 0, len(excludeChargeTypes))
	for _, v := range excludeChargeTypes {
		if t := strings.TrimSpace(v); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	if len(cleaned) > 0 {
		inner := cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:    cetypes.DimensionRecordType,
				Values: cleaned,
			},
		}
		parts = append(parts, cetypes.Expression{Not: &inner})
	}
	svc := make([]string, 0, len(excludeServiceNames))
	for _, v := range excludeServiceNames {
		if t := strings.TrimSpace(v); t != "" {
			svc = append(svc, t)
		}
	}
	if len(svc) > 0 {
		inner := cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:    cetypes.DimensionService,
				Values: svc,
			},
		}
		parts = append(parts, cetypes.Expression{Not: &inner})
	}
	accts := make([]string, 0, len(excludeAccounts))
	for _, v := range excludeAccounts {
		if t := strings.TrimSpace(v); t != "" {
			accts = append(accts, t)
		}
	}
	if len(accts) > 0 {
		inner := cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:    cetypes.DimensionLinkedAccount,
				Values: accts,
			},
		}
		parts = append(parts, cetypes.Expression{Not: &inner})
	}
	if len(includeUsageTypes) > 0 {
		parts = append(parts, cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:    cetypes.DimensionUsageType,
				Values: includeUsageTypes,
			},
		})
	}
	switch len(parts) {
	case 0:
		return nil
	case 1:
		return &parts[0]
	default:
		return &cetypes.Expression{And: parts}
	}
}

// resolveServicesContaining resolves the exact Cost Explorer SERVICE names
// whose value contains any of the given substrings (case-insensitive),
// enumerating the SERVICE dimension over [start,end). Cost Explorer's
// Dimensions filter only matches exact values, so substring exclusion (e.g.
// "Databricks") must be expanded to the concrete service strings first. A
// nil/empty substrings slice short-circuits without an API call.
func (c *Client) resolveServicesContaining(ctx context.Context, substrings []string, start, end string) ([]string, error) {
	matched, err := c.resolveDimensionContaining(ctx, "SERVICE", substrings, start, end)
	if err != nil {
		return nil, fmt.Errorf("resolve excluded services: %w", err)
	}
	return matched, nil
}

// resolveDimensionContaining returns the exact values of dimension over
// [start,end) that contain any of substrings (case-insensitive).
func (c *Client) resolveDimensionContaining(ctx context.Context, dimension string, substrings []string, start, end string) ([]string, error) {
	subs := make([]string, 0, len(substrings))
	for _, s := range substrings {
		if t := strings.ToLower(strings.TrimSpace(s)); t != "" {
			subs = append(subs, t)
		}
	}
	if len(subs) == 0 {
		return nil, nil
	}
	dv, err := c.GetDimensionValues(ctx, DimensionValuesOpts{
		Dimension: dimension,
		Start:     start,
		End:       end,
	})
	if err != nil {
		return nil, err
	}
	var matched []string
	seen := make(map[string]bool)
	for _, v := range dv.Values {
		lv := strings.ToLower(v)
		for _, sub := range subs {
			if strings.Contains(lv, sub) {
				if !seen[v] {
					seen[v] = true
					matched = append(matched, v)
				}
				break
			}
		}
	}
	return matched, nil
}

// toForecastMetric translates a GetCostAndUsage-style metric
// ("AmortizedCost") into the GetCostForecast enum value
// ("AMORTIZED_COST"). If callers already pass the UPPER_SNAKE form it is
// accepted verbatim. Cost Explorer unfortunately accepts CamelCase for
// GetCostAndUsage but strictly UPPER_SNAKE for GetCostForecast, so we
// normalize here using the AWS SDK's typed constants.
func toForecastMetric(m string) (cetypes.Metric, error) {
	switch strings.TrimSpace(m) {
	case "AmortizedCost", string(cetypes.MetricAmortizedCost):
		return cetypes.MetricAmortizedCost, nil
	case "UnblendedCost", string(cetypes.MetricUnblendedCost):
		return cetypes.MetricUnblendedCost, nil
	case "BlendedCost", string(cetypes.MetricBlendedCost):
		return cetypes.MetricBlendedCost, nil
	case "NetAmortizedCost", string(cetypes.MetricNetAmortizedCost):
		return cetypes.MetricNetAmortizedCost, nil
	case "NetUnblendedCost", string(cetypes.MetricNetUnblendedCost):
		return cetypes.MetricNetUnblendedCost, nil
	case "UsageQuantity", string(cetypes.MetricUsageQuantity):
		return cetypes.MetricUsageQuantity, nil
	case "NormalizedUsageAmount", string(cetypes.MetricNormalizedUsageAmount):
		return cetypes.MetricNormalizedUsageAmount, nil
	default:
		return "", fmt.Errorf("invalid forecast metric %q (want AmortizedCost, UnblendedCost, BlendedCost, NetAmortizedCost, NetUnblendedCost, UsageQuantity, or NormalizedUsageAmount)", m)
	}
}
