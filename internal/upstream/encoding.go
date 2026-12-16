package upstream

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

// Axios' default Accept-Encoding for the desktop daemon and bundled CLI.
const acceptEncodingAxios = "gzip, compress, deflate, br"

// doDecoded sends a request and lazily decodes responses when we explicitly
// advertise compressed encodings. Go only auto-decodes its own implicit gzip.
func doDecoded(hc *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := hc.Do(req)
	if err != nil || req.Header.Get("Accept-Encoding") == "" {
		return resp, err
	}
	return decodeResponse(resp), nil
}

func decodeResponse(resp *http.Response) *http.Response {
	if resp == nil || resp.Body == nil || resp.Uncompressed {
		return resp
	}
	body, ok := DecodeBody(resp.Header.Get("Content-Encoding"), resp.Body)
	if !ok {
		return resp
	}
	resp.Body = body
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Uncompressed = true
	return resp
}

func DecodeBody(contentEncoding string, raw io.ReadCloser) (io.ReadCloser, bool) {
	var open func(*bufio.Reader) (io.ReadCloser, error)
	switch strings.ToLower(strings.TrimSpace(contentEncoding)) {
	case "gzip", "x-gzip", "compress", "x-compress":
		open = openGzipOrZlib
	case "deflate":
		open = openDeflate
	case "br":
		open = func(r *bufio.Reader) (io.ReadCloser, error) { return io.NopCloser(brotli.NewReader(r)), nil }
	default:
		return raw, false
	}
	return &decodedBody{raw: raw, open: open}, true
}

func openGzipOrZlib(r *bufio.Reader) (io.ReadCloser, error) {
	head, err := r.Peek(2)
	if err == nil && head[0] == 0x1f && head[1] == 0x8b {
		return gzip.NewReader(r)
	}
	return zlib.NewReader(r)
}

func openDeflate(r *bufio.Reader) (io.ReadCloser, error) {
	head, err := r.Peek(1)
	if err == nil && head[0]&0x0f == 0x08 {
		return zlib.NewReader(r)
	}
	return flate.NewReader(r), nil
}

type decodedBody struct {
	raw  io.ReadCloser
	open func(*bufio.Reader) (io.ReadCloser, error)
	mu   sync.Mutex
	dec  io.ReadCloser
	err  error
}

func (b *decodedBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dec == nil && b.err == nil {
		br := bufio.NewReader(b.raw)
		if _, err := br.Peek(1); err != nil {
			if errors.Is(err, io.EOF) {
				b.err = io.EOF
			} else {
				b.err = err
			}
			return 0, b.err
		}
		dec, err := b.open(br)
		if err != nil {
			b.err = err
			return 0, err
		}
		b.dec = dec
	}
	if b.err != nil {
		return 0, b.err
	}
	return b.dec.Read(p)
}

func (b *decodedBody) Close() error {
	err := b.raw.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dec != nil {
		_ = b.dec.Close()
		b.dec = nil
	}
	b.err = http.ErrBodyReadAfterClose
	return err
}
