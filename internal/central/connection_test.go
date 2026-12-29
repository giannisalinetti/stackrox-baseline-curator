package central

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestForwardedCentralTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" {
			t.Error("wrong service identity")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := centralTransport("remote.example", path, "example.com"); err == nil {
		t.Fatal("accepted remote TLS override")
	}
	for _, tc := range []struct {
		name, ca string
		ok       bool
	}{{"example.com", path, true}, {"wrong.invalid", path, false}, {"example.com", "", false}} {
		tr, err := centralTransport("127.0.0.1", tc.ca, tc.name)
		if err != nil {
			t.Fatal(err)
		}
		client := http.Client{Transport: tr}
		res, err := client.Get(srv.URL)
		if res != nil {
			res.Body.Close()
		}
		tr.CloseIdleConnections()
		if (err == nil) != tc.ok {
			t.Fatalf("%s: unexpected TLS result: %v", tc.name, err)
		}
	}
}
