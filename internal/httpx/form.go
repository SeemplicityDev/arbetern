package httpx

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"strings"
)

var quoteEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// File is a file sent to another system; Body is read once, as the request goes out.
type File struct {
	Name        string
	ContentType string
	Size        int64
	Body        io.Reader
}

// Form builds a multipart/form-data body that streams its files, and returns it with its content type and exact length.
func Form(fields [][2]string, fileField string, files []File) (body io.Reader, contentType string, length int64, err error) {
	var (
		text  bytes.Buffer
		parts []io.Reader
	)
	w := multipart.NewWriter(&text)
	flush := func() {
		length += int64(text.Len())
		parts = append(parts, bytes.NewReader(bytes.Clone(text.Bytes())))
		text.Reset()
	}
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return nil, "", 0, err
		}
	}
	for _, f := range files {
		head := textproto.MIMEHeader{}
		head.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, quoteEscaper.Replace(fileField), quoteEscaper.Replace(f.Name)))
		head.Set("Content-Type", cmp.Or(f.ContentType, "application/octet-stream"))
		if _, err := w.CreatePart(head); err != nil {
			return nil, "", 0, err
		}
		flush()
		parts = append(parts, io.LimitReader(f.Body, f.Size))
		length += f.Size
	}
	if err := w.Close(); err != nil {
		return nil, "", 0, err
	}
	flush()
	return io.MultiReader(parts...), w.FormDataContentType(), length, nil
}
