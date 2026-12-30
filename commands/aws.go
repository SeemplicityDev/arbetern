package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/aws"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) awsTools() []llm.Tool {
	var tools []llm.Tool
	if h.awsClient != nil {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSGetCostAndUsage,
				Description: "Query AWS Cost Explorer for cost and usage data. Use this for daily/weekly/monthly cost reports, cost-by-service breakdowns, cost-by-account (for payer / linked accounts), week-over-week trend analysis, and anomaly spotting. 'start' and 'end' are YYYY-MM-DD and 'end' is EXCLUSIVE (Cost Explorer convention: to report through 2026-04-21 inclusive, pass end=2026-04-22). Default window is the last 8 days at DAILY granularity with AmortizedCost — AmortizedCost is used by default so Reserved Instance and Savings Plan up-front charges are spread evenly across their commitment term (required for accurate daily trend analysis on accounts that use RIs/SPs). Set group_by to break down by SERVICE (e.g. 'Amazon Elastic Compute Cloud - Compute', 'Amazon Relational Database Service', 'AWS Lambda'), LINKED_ACCOUNT, LEGAL_ENTITY_NAME, REGION, USAGE_TYPE, INSTANCE_TYPE, OPERATION, PURCHASE_TYPE, RECORD_TYPE; add group_by_2 for a second dimension (group keys become '<group_by value> | <group_by_2 value>', e.g. '123456789012 | EUC1-DataTransfer-Regional-Bytes'). Use include_usage_types to keep only usage types whose name CONTAINS a substring (e.g. [\"DataTransfer\"] for data transfer); all matching groups are listed, not just the top 10. Set all_groups=true to list every group instead of the top 10 (top 50 with group_by_2). Use exclude_accounts to drop whole linked accounts server-side (e.g. per-service totals without one account, already summed). Use service_filter to restrict to one exact service name (find the exact string via aws_list_dimension_values with dimension=SERVICE). Use exclude_charge_types to drop RECORD_TYPE rows that aren't real spend — pass [\"Credit\",\"Refund\",\"Tax\",\"Solution Provider Program Discount\"] to mirror the AWS console's default Charge-type filter so reported totals match the console. Use exclude_services to drop whole services whose name CONTAINS a substring (case-insensitive, e.g. [\"Databricks\"]) from the total, every group, and downstream math — the tool resolves the matching exact service names automatically, so you never need a separate grouped call just to post-filter them out. WARNING: each Cost Explorer API call costs $0.01 — avoid looping over services; prefer one grouped call over N filtered calls.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"start":{"type":"string","description":"Start date YYYY-MM-DD, inclusive. Defaults to 8 days ago."},
						"end":{"type":"string","description":"End date YYYY-MM-DD, EXCLUSIVE. Defaults to today."},
						"granularity":{"type":"string","enum":["DAILY","MONTHLY","HOURLY"],"description":"Granularity. Default DAILY."},
						"metric":{"type":"string","enum":["UnblendedCost","BlendedCost","AmortizedCost","NetAmortizedCost","NetUnblendedCost","UsageQuantity"],"description":"Cost metric. Default AmortizedCost (spreads RI/SP up-front charges across their commitment term). Use UnblendedCost to match the console's default view."},
						"group_by":{"type":"string","enum":["SERVICE","LINKED_ACCOUNT","LEGAL_ENTITY_NAME","REGION","USAGE_TYPE","INSTANCE_TYPE","OPERATION","PURCHASE_TYPE","RECORD_TYPE","AVAILABILITY_ZONE","PLATFORM","TENANCY","DATABASE_ENGINE"],"description":"Optional grouping dimension. Omit for a single total per period."},
						"group_by_2":{"type":"string","enum":["SERVICE","LINKED_ACCOUNT","LEGAL_ENTITY_NAME","REGION","USAGE_TYPE","INSTANCE_TYPE","OPERATION","PURCHASE_TYPE","RECORD_TYPE","AVAILABILITY_ZONE","PLATFORM","TENANCY","DATABASE_ENGINE"],"description":"Optional second grouping dimension, different from group_by (which is then required). Group keys become '<group_by value> | <group_by_2 value>'."},
						"service_filter":{"type":"string","description":"Exact AWS service name to restrict to (case-sensitive, e.g. 'Amazon Elastic Compute Cloud - Compute'). Use aws_list_dimension_values with dimension=SERVICE to discover exact strings."},
						"exclude_charge_types":{"type":"array","items":{"type":"string"},"description":"Optional RECORD_TYPE values to exclude (case-sensitive). Pass [\"Credit\",\"Refund\",\"Tax\",\"Solution Provider Program Discount\"] to match the console's default Charge-type filter."},
						"exclude_services":{"type":"array","items":{"type":"string"},"description":"Optional SERVICE-name substrings to exclude (case-insensitive, e.g. [\"Databricks\"]). Any service whose name contains one of these is dropped from the total and every group; the tool resolves the exact service names for you. Applies whether or not group_by=SERVICE."},
						"include_usage_types":{"type":"array","items":{"type":"string"},"description":"Optional USAGE_TYPE substrings to keep (case-insensitive, e.g. [\"DataTransfer\",\"-AWS-Out-Bytes\"]). Only usage types containing one of these are counted; the tool resolves the exact names for you. Errors if nothing in the window matches."},
						"exclude_accounts":{"type":"array","items":{"type":"string"},"description":"Optional LINKED_ACCOUNT ids to exclude (exact 12-digit ids). Their cost is removed from the total and every group server-side."},
						"all_groups":{"type":"boolean","description":"List every group per period instead of the top 10 (top 50 with group_by_2), so nothing is folded into '(other)'. Default false."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSGetCostForecast,
				Description: "Project future AWS spend using Cost Explorer's forecast model. Use this when the user asks 'how much will we spend next month / this week?'. 'start' must be >= today (CE rejects past dates) and 'end' must be within 12 months. Default window: tomorrow → +30 days at DAILY granularity. Pass exclude_charge_types to mirror the console's default Charge-type filter so the forecast matches the console's projection. Pass exclude_services to project spend with whole services removed (e.g. [\"Databricks\"]); the tool resolves the matching exact names over the last 30 settled days and excludes them from the projection, so you do not need to approximate the exclusion yourself.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"start":{"type":"string","description":"Start date YYYY-MM-DD, inclusive. Must be >= today. Defaults to tomorrow."},
						"end":{"type":"string","description":"End date YYYY-MM-DD, exclusive. Defaults to 30 days from now."},
						"granularity":{"type":"string","enum":["DAILY","MONTHLY"],"description":"Forecast granularity. Default DAILY."},
						"metric":{"type":"string","enum":["UnblendedCost","BlendedCost","AmortizedCost","NetAmortizedCost","NetUnblendedCost","UsageQuantity"],"description":"Cost metric. Default UnblendedCost."},
						"exclude_charge_types":{"type":"array","items":{"type":"string"},"description":"Optional RECORD_TYPE values to exclude (case-sensitive). Pass [\"Credit\",\"Refund\",\"Tax\",\"Solution Provider Program Discount\"] to match the console's default Charge-type filter."},
						"exclude_services":{"type":"array","items":{"type":"string"},"description":"Optional SERVICE-name substrings to exclude from the forecast (case-insensitive, e.g. [\"Databricks\"]). The tool resolves the matching exact service names over the last 30 settled days and removes them from the projection."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSListDimensionValues,
				Description: "Enumerate possible values for a Cost Explorer dimension (e.g. list every SERVICE that accrued cost in the last 30 days). Useful to discover the exact service name strings before using them as service_filter in aws_get_cost_and_usage — service names are long and finicky ('Amazon Elastic Compute Cloud - Compute', not 'EC2').",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"dimension":{"type":"string","enum":["SERVICE","LINKED_ACCOUNT","REGION","USAGE_TYPE","INSTANCE_TYPE","OPERATION","PURCHASE_TYPE","RECORD_TYPE","AVAILABILITY_ZONE","PLATFORM","TENANCY","DATABASE_ENGINE"],"description":"Dimension to list values for."},
						"start":{"type":"string","description":"Start date YYYY-MM-DD, inclusive. Defaults to 30 days ago."},
						"end":{"type":"string","description":"End date YYYY-MM-DD, exclusive. Defaults to today."},
						"search":{"type":"string","description":"Optional substring filter applied server-side."}
					},
					"required":["dimension"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSS3PutObject,
				Description: "Write (upload) text content, or a file this session handed over, to an object in an S3 bucket. The object is created or overwritten at the exact key you give (S3 objects are immutable: every write replaces the whole object, so to APPEND you must first read the object with aws_s3_get_object, concatenate your new content, and write the combined text back). 'bucket' is the bucket name — you may instead paste a full 's3://bucket/key' URI or an 'arn:aws:s3:::bucket/key' ARN and leave 'key' empty; the bucket and key are split for you. 'key' is the full object path including any folder prefixes and the filename (e.g. 'reports/2026-06-11.csv'). 'content' is the literal text stored as the object body; for a file that is not text, such as a recording or a screenshot, pass 'attachment' instead. The bucket's region is detected automatically.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"bucket":{"type":"string","description":"S3 bucket name, or a full s3://bucket/key URI or arn:aws:s3:::bucket/key ARN (the key is split out automatically when embedded here)."},
						"key":{"type":"string","description":"Full object key/path including prefixes and filename, e.g. 'reports/2026-06-11.csv'. May be omitted only when the full path is already embedded in 'bucket'."},
						"content":{"type":"string","description":"The literal text to store as the object body (e.g. CSV or JSON text). Replaces the object entirely. Leave it out when 'attachment' is set."},
						"attachment":{"type":"string","description":"Instead of 'content': a file this session handed over with arbetern-session attach, by the name it printed. Its bytes become the object body, with the file's own type unless 'content_type' is set."},
						"content_type":{"type":"string","description":"Optional MIME type. Inferred from the key extension (.csv/.json/.txt/.md) when omitted."}
					},
					"required":["bucket"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSS3GetObject,
				Description: "Read (download) the text content of an S3 object — for example to read back an object before rewriting it with appended content. Returns the object body plus its size and last-modified time. Bodies larger than 1 MiB are truncated. 'bucket' may be a bare name, an 's3://bucket/key' URI, or an 'arn:aws:s3:::bucket/key' ARN; 'key' is the full object path. An error that the object does not exist (NoSuchKey) is the normal signal that the file has not been created yet — handle it by creating the object with aws_s3_put_object.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"bucket":{"type":"string","description":"S3 bucket name, or a full s3://bucket/key URI or arn:aws:s3:::bucket/key ARN."},
						"key":{"type":"string","description":"Full object key/path, e.g. 'reports/2026-06-11.csv'. May be omitted only when embedded in 'bucket'."}
					},
					"required":["bucket"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSS3ListObjects,
				Description: "List objects in an S3 bucket, optionally under a key prefix — for example to enumerate which dated files already exist under a folder. Returns each object's key, size and last-modified time, sorted by key so date-stamped filenames come back in chronological order. One page only, capped at 1000 keys. 'bucket' may be a bare name, an 's3://' URI, or an ARN; 'prefix' narrows the listing.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"bucket":{"type":"string","description":"S3 bucket name, or a full s3://bucket/prefix URI or arn:aws:s3:::bucket/prefix ARN."},
						"prefix":{"type":"string","description":"Optional key prefix to narrow the listing, e.g. 'reports/'. Omit to list from the bucket root."},
						"max_keys":{"type":"integer","description":"Optional maximum number of keys to return (1-1000). Defaults to 1000."}
					},
					"required":["bucket"]
				}`),
			},
		})
	}
	// Athena tools — read-only SQL over the Cost and Usage Report and any
	// other table in the Glue catalog. Nothing is configured at deploy time:
	// the region, workgroup, catalog and database come from the call (a
	// prompt or skill, or the discovery tools below), and the IAM
	// policy is what bounds where a query may run. This is the surface for
	// cost questions Cost Explorer cannot answer — CUR keeps the resource
	// tags (namespace, workload, pod) its aggregated dimensions drop.
	if h.awsClient != nil {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSAthenaQuery,
				Description: "Run read-only SQL (Trino dialect) through Amazon Athena and get the rows back inline. Use this for cost attribution Cost Explorer cannot do — cost per Kubernetes namespace / workload / pod, per resource tag, or per individual resource id — by querying the Cost and Usage Report table, and for any other table in the Glue catalog. 'workgroup' and 'database' are REQUIRED and are not configured anywhere: take them from your instructions if they name them, otherwise discover them with aws_athena_catalogs (workgroups) and aws_athena_schema (databases and tables). ALWAYS filter on the table's partition columns (billing period / date) in the WHERE clause: Athena bills per byte scanned, so an unpartitioned scan over a CUR table is both slow and expensive — aws_athena_schema returns a table's partition keys for exactly this. Aggregate with GROUP BY / SUM in SQL rather than returning raw line items: only 500 rows come back by default (5000 max), and a truncated result silently hides rows your totals would need. Only read statements are accepted (SELECT / WITH / SHOW / DESCRIBE / EXPLAIN / VALUES); INSERT, CREATE TABLE AS, UNLOAD, MSCK REPAIR and every other write is rejected before it reaches AWS. A query is cancelled if it runs longer than 3 minutes.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"sql":{"type":"string","description":"The read-only SQL to run (Trino dialect). Include a partition filter in WHERE and aggregate in SQL."},
						"workgroup":{"type":"string","description":"Athena workgroup to run in. It also decides where results are written. Discover the ones this role may use with aws_athena_catalogs."},
						"database":{"type":"string","description":"Glue database (schema) to run against. Discover with aws_athena_schema."},
						"catalog":{"type":"string","description":"Optional data catalog name. Defaults to AwsDataCatalog, the built-in Glue catalog."},
						"region":{"type":"string","description":"Optional AWS region holding the workgroup and catalog (e.g. 'us-east-1'). Defaults to the deployment's signing region."},
						"max_rows":{"type":"integer","description":"Maximum rows to return (1-5000). Defaults to 500. Raise it only when the rows are genuinely needed — prefer aggregating in SQL."}
					},
					"required":["sql","workgroup","database"]
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSAthenaSchema,
				Description: "Inspect the Glue catalog behind Athena so you can write a correct query: with no arguments it lists the databases in the catalog; with 'database' it lists that database's tables; with 'database' + 'table' it returns that table's columns and — importantly — its partition keys, which your WHERE clause must filter on to keep the scan cheap. Always call this before aws_athena_query rather than guessing table or column names (CUR tables have hundreds of columns with non-obvious names).",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"database":{"type":"string","description":"Glue database to list tables from. Omit (with no table) to list the databases instead."},
						"table":{"type":"string","description":"Table to describe. Returns its columns and partition keys. Requires 'database'."},
						"catalog":{"type":"string","description":"Optional data catalog name. Defaults to AwsDataCatalog."},
						"search":{"type":"string","description":"Optional table-name filter applied server-side when listing a database's tables."},
						"workgroup":{"type":"string","description":"Optional workgroup whose permissions scope the metadata lookup. Pass the workgroup you intend to query with if metadata access is restricted."},
						"region":{"type":"string","description":"Optional AWS region. Defaults to the deployment's signing region."}
					}
				}`),
			},
		}, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolAWSAthenaCatalogs,
				Description: "List the Athena workgroups and data catalogs available in a region. Use this when you need the 'workgroup' for aws_athena_query and your instructions do not name one — the workgroup decides where a query runs and where its results are written, and only the ones this deployment's IAM role is permitted to use will actually work.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"region":{"type":"string","description":"Optional AWS region to list in (e.g. 'us-east-1'). Defaults to the deployment's signing region."}
					}
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executeAWSTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolAWSGetCostAndUsage:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable Cost Explorer tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Start              string   `json:"start"`
			End                string   `json:"end"`
			Granularity        string   `json:"granularity"`
			Metric             string   `json:"metric"`
			GroupBy            string   `json:"group_by"`
			GroupBy2           string   `json:"group_by_2"`
			ServiceFilter      string   `json:"service_filter"`
			ExcludeChargeTypes []string `json:"exclude_charge_types"`
			ExcludeServices    []string `json:"exclude_services"`
			IncludeUsageTypes  []string `json:"include_usage_types"`
			ExcludeAccounts    []string `json:"exclude_accounts"`
			AllGroups          bool     `json:"all_groups"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.GetCostAndUsage(ctx, aws.CostAndUsageOpts{
			Start:              args.Start,
			End:                args.End,
			Granularity:        args.Granularity,
			Metric:             args.Metric,
			GroupBy:            args.GroupBy,
			GroupBy2:           args.GroupBy2,
			ServiceFilter:      args.ServiceFilter,
			ExcludeChargeTypes: args.ExcludeChargeTypes,
			ExcludeServices:    args.ExcludeServices,
			IncludeUsageTypes:  args.IncludeUsageTypes,
			ExcludeAccounts:    args.ExcludeAccounts,
			AllGroups:          args.AllGroups,
		})
		if err != nil {
			return fmt.Sprintf("Error fetching AWS cost and usage: %v", err), true
		}
		callLogger(userID, channelID).Info("read AWS cost and usage", logs.FromAttr(res.Start), logs.UntilAttr(res.End), granularityAttr(res.Granularity), logs.MetricAttr(res.Metric), groupByAttr(res.GroupBy), filterAttr(args.ServiceFilter))
		return aws.FormatCostAndUsage(res), true

	case ToolAWSGetCostForecast:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable Cost Explorer tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Start              string   `json:"start"`
			End                string   `json:"end"`
			Granularity        string   `json:"granularity"`
			Metric             string   `json:"metric"`
			ExcludeChargeTypes []string `json:"exclude_charge_types"`
			ExcludeServices    []string `json:"exclude_services"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.GetCostForecast(ctx, aws.ForecastOpts{
			Start:              args.Start,
			End:                args.End,
			Granularity:        args.Granularity,
			Metric:             args.Metric,
			ExcludeChargeTypes: args.ExcludeChargeTypes,
			ExcludeServices:    args.ExcludeServices,
		})
		if err != nil {
			return fmt.Sprintf("Error fetching AWS cost forecast: %v", err), true
		}
		callLogger(userID, channelID).Info("read an AWS cost forecast", logs.FromAttr(res.Start), logs.UntilAttr(res.End), granularityAttr(res.Granularity), logs.MetricAttr(res.Metric))
		return aws.FormatForecast(res), true

	case ToolAWSListDimensionValues:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable Cost Explorer tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Dimension string `json:"dimension"`
			Start     string `json:"start"`
			End       string `json:"end"`
			Search    string `json:"search"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if args.Dimension == "" {
			return "Error: dimension is required (e.g. SERVICE, LINKED_ACCOUNT, REGION).", true
		}
		res, err := h.awsClient.GetDimensionValues(ctx, aws.DimensionValuesOpts{
			Dimension: args.Dimension,
			Start:     args.Start,
			End:       args.End,
			Search:    args.Search,
		})
		if err != nil {
			return fmt.Sprintf("Error listing AWS dimension values: %v", err), true
		}
		callLogger(userID, channelID).Info("listed the values of an AWS cost dimension", dimensionAttr(res.Dimension), logs.FromAttr(res.Start), logs.UntilAttr(res.End), logs.CountAttr(len(res.Values)))
		return aws.FormatDimensionValues(res), true

	case ToolAWSS3PutObject:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable AWS S3 tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Bucket      string  `json:"bucket"`
			Key         string  `json:"key"`
			Content     *string `json:"content"`
			Attachment  string  `json:"attachment"`
			ContentType string  `json:"content_type"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		var (
			res *aws.S3PutResult
			err error
		)
		file := strings.TrimSpace(args.Attachment) != ""
		switch {
		case !file && args.Content == nil, file && args.Content != nil && *args.Content != "":
			return "Error: pass either 'content' or 'attachment'. Nothing was written.", true
		case file:
			files, errMsg := h.pickFiles(ctx, []string{args.Attachment})
			if errMsg != "" {
				return errMsg, true
			}
			err = h.sendFiles(ctx, files, func(out []httpx.File) error {
				out[0].ContentType = cmp.Or(strings.TrimSpace(args.ContentType), out[0].ContentType)
				res, err = h.awsClient.S3PutFile(ctx, args.Bucket, args.Key, out[0], h.mark(userID))
				return err
			})
		default:
			res, err = h.awsClient.S3PutObject(ctx, args.Bucket, args.Key, []byte(*args.Content), args.ContentType, h.mark(userID))
		}
		if err != nil {
			return fmt.Sprintf("Error writing S3 object: %v", err), true
		}
		callLogger(userID, channelID).Info("wrote an S3 object", bucketAttr(res.Bucket), logs.PathAttr(res.Key), logs.RegionAttr(res.Region), logs.BytesAttr(res.Size))
		return aws.FormatS3Put(res), true

	case ToolAWSS3GetObject:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable AWS S3 tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Bucket string `json:"bucket"`
			Key    string `json:"key"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.S3GetObject(ctx, args.Bucket, args.Key)
		if err != nil {
			return fmt.Sprintf("Error reading S3 object: %v", err), true
		}
		callLogger(userID, channelID).Info("read an S3 object", bucketAttr(res.Bucket), logs.PathAttr(res.Key), logs.RegionAttr(res.Region), logs.BytesAttr(res.Size), truncatedAttr(res.Truncated))
		return aws.FormatS3Get(res), true

	case ToolAWSS3ListObjects:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable AWS S3 tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Bucket  string `json:"bucket"`
			Prefix  string `json:"prefix"`
			MaxKeys int    `json:"max_keys"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.S3ListObjects(ctx, args.Bucket, args.Prefix, args.MaxKeys)
		if err != nil {
			return fmt.Sprintf("Error listing S3 objects: %v", err), true
		}
		callLogger(userID, channelID).Info("listed S3 objects", bucketAttr(res.Bucket), logs.PathAttr(res.Prefix), logs.RegionAttr(res.Region), logs.CountAttr(len(res.Objects)))
		return aws.FormatS3List(res), true

	case ToolAWSAthenaQuery:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable the Athena tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			SQL       string `json:"sql"`
			Workgroup string `json:"workgroup"`
			Database  string `json:"database"`
			Catalog   string `json:"catalog"`
			Region    string `json:"region"`
			MaxRows   int    `json:"max_rows"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.AthenaQuery(ctx, aws.AthenaQueryOpts{
			SQL:       args.SQL,
			Workgroup: args.Workgroup,
			Database:  args.Database,
			Catalog:   args.Catalog,
			Region:    args.Region,
			MaxRows:   args.MaxRows,
		})
		if err != nil {
			return fmt.Sprintf("Error running Athena query: %v", err), true
		}
		callLogger(userID, channelID).Info("ran an Athena query", logs.RegionAttr(res.Region), workgroupAttr(res.Workgroup), databaseAttr(res.Database), rowsAttr(res.RowCount), scannedBytesAttr(res.DataScannedBytes), queryIDAttr(res.QueryExecutionID))
		return aws.FormatAthenaQuery(res), true

	case ToolAWSAthenaSchema:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable the Athena tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Database  string `json:"database"`
			Table     string `json:"table"`
			Catalog   string `json:"catalog"`
			Search    string `json:"search"`
			Workgroup string `json:"workgroup"`
			Region    string `json:"region"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.AthenaSchema(ctx, aws.AthenaSchemaOpts{
			Database:  args.Database,
			Table:     args.Table,
			Catalog:   args.Catalog,
			Search:    args.Search,
			Workgroup: args.Workgroup,
			Region:    args.Region,
		})
		if err != nil {
			return fmt.Sprintf("Error reading Athena catalog: %v", err), true
		}
		callLogger(userID, channelID).Info("read an Athena schema", logs.RegionAttr(res.Region), catalogAttr(res.Catalog), databaseAttr(res.Database), tableAttr(args.Table), databaseCountAttr(len(res.Databases)), tableCountAttr(len(res.Tables)))
		return aws.FormatAthenaSchema(res), true

	case ToolAWSAthenaCatalogs:
		if h.awsClient == nil {
			return "Error: AWS integration is not configured. Set AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY (or AWS_PROFILE, or EKS IRSA via AWS_WEB_IDENTITY_TOKEN_FILE + AWS_ROLE_ARN) to enable the Athena tools.", true
		}
		args, errMsg := parseToolArgs[struct {
			Region string `json:"region"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		res, err := h.awsClient.AthenaCatalogs(ctx, aws.AthenaCatalogsOpts{Region: args.Region})
		if err != nil {
			return fmt.Sprintf("Error listing Athena workgroups: %v", err), true
		}
		callLogger(userID, channelID).Info("listed Athena catalogs", logs.RegionAttr(res.Region), workgroupCountAttr(len(res.Workgroups)), logs.CountAttr(len(res.Catalogs)))
		return aws.FormatAthenaCatalogs(res), true

	default:
		return "", false
	}
}
