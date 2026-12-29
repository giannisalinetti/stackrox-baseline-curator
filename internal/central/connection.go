package central

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// CollectConfigured uses the same verified connection for both CLI entrypoints.
func CollectConfigured(ctx context.Context, opt Options, ca, serverName string) (Report, error) {
	addr := strings.TrimSpace(os.Getenv("ROX_CENTRAL_ADDRESS"))
	if !strings.Contains(addr, "://") {
		addr = "https://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return Report{}, errors.New("ROX_CENTRAL_ADDRESS must be an HTTPS host[:port]")
	}
	token := strings.TrimSpace(os.Getenv("ROX_READ_TOKEN"))
	if token == "" {
		return Report{}, errors.New("ROX_READ_TOKEN is required")
	}
	tr, err := centralTransport(u.Hostname(), ca, serverName)
	if err != nil {
		return Report{}, err
	}

	defer tr.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return Collect(ctx, tr, "https://"+u.Host, token, opt)
}

func centralTransport(host, ca, serverName string) (*http.Transport, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if serverName != "" {
		if host != "127.0.0.1" && host != "::1" && host != "localhost" {
			return nil, errors.New("-tls-server-name requires a loopback Central address")
		}
		tr.Proxy = nil
	}
	tr.TLSClientConfig = &tls.Config{ServerName: serverName}
	if ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil {
			return nil, err
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("invalid CA bundle")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	return tr, nil
}
