package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// PartSize is how much of a stream PutStream holds in memory at a time.
const PartSize = 8 << 20

const abortTimeout = 15 * time.Second

// ErrRange reports a byte range the object does not have.
var ErrRange = errors.New("range not satisfiable")

// Blob is an object read as a stream; the caller closes Body.
type Blob struct {
	Body io.ReadCloser
	// Size is how many bytes Body holds: the whole object, or the part ContentRange names.
	Size         int64
	ContentType  string
	ContentRange string
	ETag         string
	LastModified time.Time
}

// PutStream writes body under key with the given object tags and returns how many bytes it held; an unmet cond is ErrConflict.
func (b *Backend) PutStream(ctx context.Context, key string, body io.Reader, contentType string, tags map[string]string, cond Condition) (int64, error) {
	if b.readOnly {
		return 0, fmt.Errorf("put %s: %w", key, ErrReadOnly)
	}
	if b.mem != nil {
		all, err := io.ReadAll(body)
		if err != nil {
			return 0, fmt.Errorf("read %s: %w", key, err)
		}
		return int64(len(all)), b.mem.putBlob(b.prefix+key, all, contentType, cond)
	}
	buf := make([]byte, PartSize)
	n, last, err := fill(body, buf)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", key, err)
	}
	if last {
		_, err := b.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), Body: bytes.NewReader(buf[:n]),
			ContentType: optional(contentType), Tagging: tagging(tags),
			IfMatch: optional(cond.IfMatch), IfNoneMatch: absent(cond),
		})
		if err != nil {
			return 0, putError(key, cond, err)
		}
		return int64(n), nil
	}
	return b.putParts(ctx, key, body, buf, n, contentType, tags, cond)
}

func (b *Backend) putParts(ctx context.Context, key string, body io.Reader, buf []byte, n int, contentType string, tags map[string]string, cond Condition) (int64, error) {
	started, err := b.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), ContentType: optional(contentType), Tagging: tagging(tags),
		// S3 checks and keeps the parts' checksums only for an upload that names its algorithm.
		ChecksumAlgorithm: types.ChecksumAlgorithmCrc32,
	})
	if err != nil {
		return 0, putError(key, cond, err)
	}
	total, parts, err := b.uploadParts(ctx, key, started.UploadId, body, buf, n)
	if err == nil {
		_, err = b.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
			Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), UploadId: started.UploadId,
			MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
			IfMatch:         optional(cond.IfMatch), IfNoneMatch: absent(cond),
		})
	}
	if err != nil {
		// The parts already stored are billed until the upload is aborted, so that does not wait on the caller's context.
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortTimeout)
		defer cancel()
		_, abortErr := b.client.AbortMultipartUpload(actx, &s3.AbortMultipartUploadInput{Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), UploadId: started.UploadId})
		return 0, errors.Join(putError(key, cond, err), abortErr)
	}
	return total, nil
}

func (b *Backend) uploadParts(ctx context.Context, key string, upload *string, body io.Reader, buf []byte, n int) (int64, []types.CompletedPart, error) {
	var (
		total int64
		parts []types.CompletedPart
	)
	for number := int32(1); ; number++ {
		sum := awsv2.String(base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(buf[:n]))))
		out, err := b.client.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), UploadId: upload, PartNumber: awsv2.Int32(number), Body: bytes.NewReader(buf[:n]),
			ChecksumCRC32: sum,
		})
		if err != nil {
			return 0, nil, err
		}
		total += int64(n)
		parts = append(parts, types.CompletedPart{ETag: out.ETag, PartNumber: awsv2.Int32(number), ChecksumCRC32: sum})
		var last bool
		if n, last, err = fill(body, buf); err != nil {
			return 0, nil, fmt.Errorf("read %s: %w", key, err)
		}
		// A stream that ended on a part's boundary leaves nothing for a further part.
		if last && n == 0 {
			return total, parts, nil
		}
	}
}

func fill(r io.Reader, buf []byte) (n int, ended bool, err error) {
	// Not io.ReadFull: it reports a body that was cut short, io.ErrUnexpectedEOF, the way it reports one that ended.
	for n < len(buf) {
		m, err := r.Read(buf[n:])
		n += m
		switch {
		case errors.Is(err, io.EOF):
			return n, true, nil
		case err != nil:
			return n, false, err
		}
	}
	return n, false, nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return awsv2.String(s)
}

func absent(cond Condition) *string {
	if !cond.IfNoneMatch {
		return nil
	}
	return awsv2.String("*")
}

func putError(key string, cond Condition, err error) error {
	switch {
	case isConflict(err):
		return ErrConflict
	case cond.IfMatch != "" && isNotFound(err):
		return ErrNotFound
	}
	return fmt.Errorf("put %s: %w", key, err)
}

func tagging(tags map[string]string) *string {
	if len(tags) == 0 {
		return nil
	}
	v := url.Values{}
	for name, value := range tags {
		v.Set(name, value)
	}
	return awsv2.String(v.Encode())
}

// Open reads the object at key as a stream: all of it, or the HTTP Range value byteRange names.
func (b *Backend) Open(ctx context.Context, key, byteRange string) (*Blob, error) {
	if b.mem != nil {
		return b.mem.open(b.prefix+key, byteRange)
	}
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: awsv2.String(b.bucket), Key: b.fullKey(key), Range: optional(byteRange)})
	if err != nil {
		switch {
		case isNotFound(err):
			return nil, ErrNotFound
		case hasStatus(err, http.StatusRequestedRangeNotSatisfiable):
			return nil, ErrRange
		}
		return nil, fmt.Errorf("get %s: %w", key, err)
	}
	return &Blob{
		Body: out.Body, Size: awsv2.ToInt64(out.ContentLength), ContentType: awsv2.ToString(out.ContentType),
		ContentRange: awsv2.ToString(out.ContentRange), ETag: etag(out.ETag), LastModified: awsv2.ToTime(out.LastModified).UTC(),
	}, nil
}
