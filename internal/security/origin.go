package security

import (
	"net/http"
	"net/url"
	"strings"
)

func sameOrigin(origin string, target *url.URL) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, target.Host) && strings.EqualFold(u.Scheme, target.Scheme)
}

func credential(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "cookie", "cookie2", "authorization", "proxy-authorization":
		return true
	}
	return false
}

func ScopedHeaders(origin, target string, h map[string]string) map[string]string {
	out := make(map[string]string, len(h))
	u, err := url.Parse(target)
	allowed := err == nil && sameOrigin(origin, u)
	for k, v := range h {
		if allowed || !credential(k) {
			out[k] = v
		}
	}
	return out
}

// Enforce at the transport boundary on every hop, including redirected
// requests, direct CDN requests and cookies supplied by a Jar.
type scopedTransport struct {
	http.RoundTripper
	origin string
}

func (t scopedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !sameOrigin(t.origin, req.URL) {
		req = req.Clone(req.Context())
		req.URL.User = nil
		for k := range req.Header {
			if credential(k) {
				delete(req.Header, k)
			}
		}
	}
	return t.RoundTripper.RoundTrip(req)
}
func (t scopedTransport) CloseIdleConnections() {
	if c, ok := t.RoundTripper.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
func ScopedClient(client *http.Client, origin string) *http.Client {
	c := *client
	if c.Transport == nil {
		c.Transport = http.DefaultTransport
	}
	c.Transport = scopedTransport{c.Transport, origin}
	return &c
}
