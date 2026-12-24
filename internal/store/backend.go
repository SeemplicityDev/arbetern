package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

var (
	ErrNotFound    = errors.New("object not found")
	ErrNotModified = errors.New("object has not changed")
	ErrConflict    = errors.New("object was modified concurrently")
	ErrReadOnly    = errors.New("state backend is read-only")
)

const (
	defaultRegion = "us-east-1"
	opTimeout     = 20 * time.Second
	listTimeout   = 2 * time.Minute
	maxBodyBytes  = 64 << 20
)

// Backend is the bucket and key prefix holding all service state.
type Backend struct {
	client   *s3.Client
	bucket   string
	prefix   string
	region   string
	mem      *memory
	readOnly bool
}

// Object describes one stored object. Key is relative to the backend prefix.
type Object struct {
	Key          string
	ETag         string
	Size         int64
	LastModified time.Time
}

// Folder is one page of what lies directly under a prefix, in key order: subfolders, whose keys end in "/", and objects.
type Folder struct {
	Folders []string
	Objects []Object
	Next    string // the entry the next page starts after, empty on the last page
}

// Condition makes a write depend on the object's current state.
type Condition struct {
	IfMatch     string
	IfNoneMatch bool
}

// Open connects to the bucket named by target, which may be an ARN
// (arn:aws:s3:::bucket/prefix), an s3:// URI or bucket/prefix. Credentials
// come from the default AWS chain; the bucket's own region is detected.
func Open(ctx context.Context, target string) (*Backend, error) {
	bucket, prefix := parseTarget(target)
	if bucket == "" {
		return nil, fmt.Errorf("state backend %q: bucket is required", target)
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithDefaultRegion(defaultRegion))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		return nil, fmt.Errorf("resolve AWS credentials: %w", err)
	}
	region, err := bucketRegion(ctx, cfg, bucket)
	if err != nil {
		return nil, err
	}
	if prefix != "" {
		prefix += "/"
	}
	return &Backend{
		client: s3.NewFromConfig(cfg, func(o *s3.Options) { o.Region = region }),
		bucket: bucket,
		prefix: prefix,
		region: region,
	}, nil
}

func parseTarget(target string) (bucket, prefix string) {
	t := strings.TrimSpace(target)
	if i := strings.Index(t, ":::"); i >= 0 {
		t = t[i+3:]
	}
	if len(t) >= 5 && strings.EqualFold(t[:5], "s3://") {
		t = t[5:]
	}
	t = strings.Trim(t, "/")
	if i := strings.IndexByte(t, '/'); i >= 0 {
		return t[:i], strings.Trim(t[i+1:], "/")
	}
	return t, ""
}

func bucketRegion(ctx context.Context, cfg awsv2.Config, bucket string) (string, error) {
	out, err := s3.NewFromConfig(cfg).HeadBucket(ctx, &s3.HeadBucketInput{Bucket: awsv2.String(bucket)})
	if err == nil {
		if r := awsv2.ToString(out.BucketRegion); r != "" {
			return r, nil
		}
		return cfg.Region, nil
	}
	var re *awshttp.ResponseError
	if errors.As(err, &re) && re.Response != nil {
		if r := re.Response.Header.Get("x-amz-bucket-region"); r != "" {
			return r, nil
		}
	}
	return "", fmt.Errorf("resolve region of bucket %q: %w", bucket, err)
}

func (b *Backend) String() string {
	if b.mem != nil {
		return "memory://" + b.prefix
	}
	return "s3://" + b.bucket + "/" + b.prefix
}

// Region is the region the bucket lives in.
func (b *Backend) Region() string { return b.region }

// Bucket is the S3 bucket name.
func (b *Backend) Bucket() string { return b.bucket }

// Prefix is the key prefix every object lives under.
func (b *Backend) Prefix() string { return b.prefix }

func (b *Backend) fullKey(key string) *string { return awsv2.String(b.prefix + key) }

func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// Get returns the object body and ETag, or ErrNotFound.
func (b *Backend) Get(ctx context.Context, key string) ([]byte, string, error) {
	return b.GetChanged(ctx, key, "")
}

// GetChanged is Get for a caller that holds the version with the ETag have: ErrNotModified while it is the current one.
func (b *Backend) GetChanged(ctx context.Context, key, have string) ([]byte, string, error) {
	if b.mem != nil {
		return b.mem.get(b.prefix+key, have)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	in := &s3.GetObjectInput{Bucket: awsv2.String(b.bucket), Key: b.fullKey(key)}
	if have != "" {
		in.IfNoneMatch = awsv2.String(`"` + have + `"`)
	}
	out, err := b.client.GetObject(ctx, in)
	if err != nil {
		switch {
		case isNotFound(err):
			return nil, "", ErrNotFound
		case hasStatus(err, http.StatusNotModified):
			return nil, "", ErrNotModified
		}
		return nil, "", fmt.Errorf("get %s: %w", key, err)
	}
	defer func() { _ = out.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(out.Body, maxBodyBytes))
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", key, err)
	}
	return body, etag(out.ETag), nil
}

// Put writes body and returns the new ETag. An unmet Condition yields
// ErrConflict; an IfMatch against a missing object yields ErrNotFound.
func (b *Backend) Put(ctx context.Context, key string, body []byte, contentType string, cond Condition) (string, error) {
	if b.readOnly {
		return "", fmt.Errorf("put %s: %w", key, ErrReadOnly)
	}
	if b.mem != nil {
		return b.mem.put(b.prefix+key, body, cond)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	in := &s3.PutObjectInput{Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), Body: bytes.NewReader(body)}
	if contentType != "" {
		in.ContentType = awsv2.String(contentType)
	}
	if cond.IfMatch != "" {
		in.IfMatch = awsv2.String(cond.IfMatch)
	}
	if cond.IfNoneMatch {
		in.IfNoneMatch = awsv2.String("*")
	}
	out, err := b.client.PutObject(ctx, in)
	if err != nil {
		switch {
		case isConflict(err):
			return "", ErrConflict
		case isNotFound(err):
			return "", ErrNotFound
		}
		return "", fmt.Errorf("put %s: %w", key, err)
	}
	return etag(out.ETag), nil
}

// Delete removes an object; a missing object is not an error. With ifMatch
// set, the object is only removed while it still carries that ETag.
func (b *Backend) Delete(ctx context.Context, key, ifMatch string) error {
	if b.readOnly {
		return fmt.Errorf("delete %s: %w", key, ErrReadOnly)
	}
	if b.mem != nil {
		return b.mem.delete(b.prefix+key, ifMatch)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	in := &s3.DeleteObjectInput{Bucket: awsv2.String(b.bucket), Key: b.fullKey(key)}
	if ifMatch != "" {
		in.IfMatch = awsv2.String(ifMatch)
	}
	if _, err := b.client.DeleteObject(ctx, in); err != nil {
		switch {
		case isConflict(err):
			return ErrConflict
		case isNotFound(err):
			return nil
		}
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// List returns every object under prefix, following pagination.
func (b *Backend) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	if err := b.Each(ctx, prefix, func(o Object) { out = append(out, o) }); err != nil {
		return nil, err
	}
	return out, nil
}

// Each calls fn with every object under prefix in key order, holding one page of the listing at a time.
func (b *Backend) Each(ctx context.Context, prefix string, fn func(Object)) error {
	if b.mem != nil {
		for _, o := range b.mem.list(b.prefix, prefix) {
			fn(o)
		}
		return nil
	}
	ctx, cancel := withTimeout(ctx, listTimeout)
	defer cancel()
	pager := s3.NewListObjectsV2Paginator(b.client, &s3.ListObjectsV2Input{
		Bucket: awsv2.String(b.bucket),
		Prefix: b.fullKey(prefix),
	})
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list %q: %w", prefix, err)
		}
		for _, o := range page.Contents {
			fn(b.object(o))
		}
	}
	return nil
}

// ListFolder returns the entries directly under prefix that follow the entry after, at most limit of them (S3 allows 1,000).
func (b *Backend) ListFolder(ctx context.Context, prefix, after string, limit int32) (Folder, error) {
	if b.mem != nil {
		return b.mem.folder(b.prefix, prefix, after, int(limit)), nil
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	in := &s3.ListObjectsV2Input{
		Bucket:    awsv2.String(b.bucket),
		Prefix:    b.fullKey(prefix),
		Delimiter: awsv2.String("/"),
		MaxKeys:   awsv2.Int32(limit),
	}
	if after != "" {
		in.StartAfter = b.fullKey(after)
	}
	var f Folder
	pager := s3.NewListObjectsV2Paginator(b.client, in)
	// S3 may answer with fewer entries than asked for, none included, and still have more.
	for pager.HasMorePages() && len(f.Folders)+len(f.Objects) == 0 {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return Folder{}, fmt.Errorf("list %q: %w", prefix, err)
		}
		for _, p := range page.CommonPrefixes {
			f.Folders = append(f.Folders, strings.TrimPrefix(awsv2.ToString(p.Prefix), b.prefix))
		}
		for _, o := range page.Contents {
			// The S3 console keeps an empty object under the folder's own name for a folder made by hand.
			if !isFolderMarker(awsv2.ToString(o.Key)) {
				f.Objects = append(f.Objects, b.object(o))
			}
		}
	}
	if pager.HasMorePages() {
		f.Next = f.last()
	}
	return f, nil
}

func isFolderMarker(key string) bool { return strings.HasSuffix(key, "/") }

func (f Folder) last() string {
	var folder, object string
	if n := len(f.Folders); n > 0 {
		folder = f.Folders[n-1]
	}
	if n := len(f.Objects); n > 0 {
		object = f.Objects[n-1].Key
	}
	return max(folder, object)
}

func (b *Backend) object(o types.Object) Object {
	return Object{
		Key:          strings.TrimPrefix(awsv2.ToString(o.Key), b.prefix),
		ETag:         etag(o.ETag),
		Size:         awsv2.ToInt64(o.Size),
		LastModified: awsv2.ToTime(o.LastModified).UTC(),
	}
}

// Stat returns the size and modification time of the object at key, or ErrNotFound.
func (b *Backend) Stat(ctx context.Context, key string) (Object, error) {
	if b.mem != nil {
		return b.mem.stat(b.prefix, key)
	}
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	out, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: awsv2.String(b.bucket), Key: b.fullKey(key)})
	if err != nil {
		if isNotFound(err) {
			return Object{}, ErrNotFound
		}
		return Object{}, fmt.Errorf("stat %s: %w", key, err)
	}
	obj := Object{Key: key, ETag: etag(out.ETag)}
	if out.ContentLength != nil {
		obj.Size = *out.ContentLength
	}
	if out.LastModified != nil {
		obj.LastModified = out.LastModified.UTC()
	}
	return obj, nil
}

// GetJSON decodes the object at key into a fresh *T.
func GetJSON[T any](ctx context.Context, b *Backend, key string) (*T, string, error) {
	return GetChangedJSON[T](ctx, b, key, "")
}

// GetChangedJSON is GetJSON over GetChanged.
func GetChangedJSON[T any](ctx context.Context, b *Backend, key, have string) (*T, string, error) {
	body, tag, err := b.GetChanged(ctx, key, have)
	if err != nil {
		return nil, "", err
	}
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, "", fmt.Errorf("decode %s: %w", key, err)
	}
	return &v, tag, nil
}

// PutJSON writes v as indented JSON.
func PutJSON(ctx context.Context, b *Backend, key string, v any, cond Condition) (string, error) {
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return b.Put(ctx, key, body, "application/json", cond)
}

func etag(p *string) string { return strings.Trim(awsv2.ToString(p), `"`) }

func isNotFound(err error) bool {
	var nsk *types.NoSuchKey
	var nf *types.NotFound
	return errors.As(err, &nsk) || errors.As(err, &nf) || hasStatus(err, http.StatusNotFound)
}

func hasStatus(err error, code int) bool {
	var re *awshttp.ResponseError
	return errors.As(err, &re) && re.HTTPStatusCode() == code
}

func isConflict(err error) bool {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "PreconditionFailed", "ConditionalRequestConflict":
			return true
		}
	}
	return hasStatus(err, http.StatusPreconditionFailed) || hasStatus(err, http.StatusConflict)
}
