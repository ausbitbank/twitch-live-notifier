package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestTLSClientIPTrustedProxies(t *testing.T) {
	trusted := []string{"127.0.0.1/32", "10.0.0.0/8", "::1/128"}
	cases := []struct {
		name       string
		remoteAddr string
		forwarded  []string
		trusted    []string
		want       string
	}{
		{
			name:       "no trusted proxies ignores forwarded header",
			remoteAddr: "203.0.113.5:4000",
			forwarded:  []string{"198.51.100.7"},
			want:       "203.0.113.5",
		},
		{
			name:       "untrusted peer cannot spoof forwarded header",
			remoteAddr: "203.0.113.5:4000",
			forwarded:  []string{"198.51.100.7"},
			trusted:    trusted,
			want:       "203.0.113.5",
		},
		{
			name:       "trusted peer uses forwarded client",
			remoteAddr: "127.0.0.1:8787",
			forwarded:  []string{"198.51.100.7"},
			trusted:    trusted,
			want:       "198.51.100.7",
		},
		{
			name:       "walks past trusted proxies right to left",
			remoteAddr: "127.0.0.1:8787",
			forwarded:  []string{"198.51.100.7, 10.1.2.3"},
			trusted:    trusted,
			want:       "198.51.100.7",
		},
		{
			name:       "multiple forwarded headers are joined",
			remoteAddr: "127.0.0.1:8787",
			forwarded:  []string{"198.51.100.7", "10.1.2.3"},
			trusted:    trusted,
			want:       "198.51.100.7",
		},
		{
			name:       "malformed chain falls back to peer",
			remoteAddr: "127.0.0.1:8787",
			forwarded:  []string{"not-an-ip, 10.1.2.3"},
			trusted:    trusted,
			want:       "127.0.0.1",
		},
		{
			name:       "ipv6 peer and client",
			remoteAddr: "[::1]:8787",
			forwarded:  []string{"2001:db8::42"},
			trusted:    trusted,
			want:       "2001:db8::42",
		},
		{
			name:       "all hops trusted returns leftmost",
			remoteAddr: "127.0.0.1:8787",
			forwarded:  []string{"10.0.0.2, 10.0.0.3"},
			trusted:    trusted,
			want:       "10.0.0.2",
		},
		{
			name:       "remote address without port",
			remoteAddr: "203.0.113.5",
			trusted:    trusted,
			want:       "203.0.113.5",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.RemoteAddr = testCase.remoteAddr
			for _, value := range testCase.forwarded {
				request.Header.Add("X-Forwarded-For", value)
			}
			if got := clientIP(request, testCase.trusted); got != testCase.want {
				t.Fatalf("clientIP = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestTLSParseTrustedProxiesFlag(t *testing.T) {
	proxies, err := parseTrustedProxiesFlag("127.0.0.1, 10.0.0.0/8, ::1")
	if err != nil {
		t.Fatalf("parseTrustedProxiesFlag: %v", err)
	}
	if len(proxies) != 3 {
		t.Fatalf("proxies = %#v, want 3 entries", proxies)
	}
	for _, candidate := range []string{"127.0.0.1", "10.9.8.7", "::1"} {
		if !ipMatchesTrusted(candidate, proxies) {
			t.Errorf("%s was not matched as trusted", candidate)
		}
	}
	if ipMatchesTrusted("203.0.113.5", proxies) {
		t.Error("untrusted IP was matched")
	}

	empty, err := parseTrustedProxiesFlag(" , ")
	if err != nil {
		t.Fatalf("parseTrustedProxiesFlag empty: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty flag produced %#v", empty)
	}
	if _, err := parseTrustedProxiesFlag("127.0.0.1, not-an-ip"); err == nil {
		t.Fatal("invalid trusted proxy was accepted")
	}
}

func TestTLSSelfSignedCertificateGenerationAndReuse(t *testing.T) {
	certPEM, keyPEM, err := generateSelfSignedCert()
	if err != nil {
		t.Fatalf("generateSelfSignedCert: %v", err)
	}
	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		t.Fatal("certificate PEM did not decode")
	}
	certificate, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	publicKey, ok := certificate.PublicKey.(*ecdsa.PublicKey)
	if !ok || publicKey.Curve != elliptic.P256() {
		t.Fatalf("public key = %T, want ECDSA P-256", certificate.PublicKey)
	}
	if certificate.NotAfter.Sub(certificate.NotBefore) < 364*24*time.Hour {
		t.Fatalf("certificate validity = %v", certificate.NotAfter.Sub(certificate.NotBefore))
	}
	if len(certificate.DNSNames) != 1 || certificate.DNSNames[0] != "localhost" {
		t.Fatalf("DNSNames = %v", certificate.DNSNames)
	}
	foundIPv4, foundIPv6 := false, false
	for _, ip := range certificate.IPAddresses {
		if ip.String() == "127.0.0.1" {
			foundIPv4 = true
		}
		if ip.String() == "::1" {
			foundIPv6 = true
		}
	}
	if !foundIPv4 || !foundIPv6 {
		t.Fatalf("IPAddresses = %v", certificate.IPAddresses)
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}

	configDir := t.TempDir()
	certPath, keyPath, err := ensureSelfSignedCert(configDir)
	if err != nil {
		t.Fatalf("ensureSelfSignedCert: %v", err)
	}
	if !strings.HasPrefix(certPath, filepath.Join(configDir, "tls")) {
		t.Fatalf("certPath = %q", certPath)
	}
	for _, path := range []string{certPath, keyPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", path, info.Mode().Perm())
		}
	}
	firstCert, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatalf("read cert: %v", err)
	}
	againCert, againKey, err := ensureSelfSignedCert(configDir)
	if err != nil {
		t.Fatalf("ensureSelfSignedCert reuse: %v", err)
	}
	if againCert != certPath || againKey != keyPath {
		t.Fatalf("reused paths = %q, %q", againCert, againKey)
	}
	secondCert, err := os.ReadFile(againCert)
	if err != nil {
		t.Fatalf("read reused cert: %v", err)
	}
	if string(secondCert) != string(firstCert) {
		t.Fatal("ensureSelfSignedCert replaced an existing valid certificate")
	}
}

func TestTLSValidateOptionsAndHTTPSHealthcheck(t *testing.T) {
	cases := []struct {
		name    string
		options serverOptions
		wantErr bool
	}{
		{name: "plain", options: serverOptions{}},
		{name: "self-signed", options: serverOptions{TLSSelfSigned: true}},
		{name: "cert only", options: serverOptions{TLSCertPath: "cert.pem"}, wantErr: true},
		{name: "key only", options: serverOptions{TLSKeyPath: "key.pem"}, wantErr: true},
		{name: "cert and key", options: serverOptions{TLSCertPath: "cert.pem", TLSKeyPath: "key.pem"}},
		{name: "self-signed and files", options: serverOptions{TLSCertPath: "cert.pem", TLSKeyPath: "key.pem", TLSSelfSigned: true}, wantErr: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := validateTLSOptions(testCase.options)
			if (err != nil) != testCase.wantErr {
				t.Fatalf("validateTLSOptions err = %v, wantErr %v", err, testCase.wantErr)
			}
		})
	}

	app := newTestApp(t)
	dashboard, err := startDashboardWithOptions(app, func() {}, "127.0.0.1:0", serverOptions{TLSSelfSigned: true})
	if err != nil {
		t.Fatalf("startDashboardWithOptions: %v", err)
	}
	defer dashboard.Shutdown(t.Context())
	if !strings.HasPrefix(dashboard.URL(), "https://") {
		t.Fatalf("dashboard URL = %q, want https", dashboard.URL())
	}
	if err := checkHealthAllowSelfSigned(dashboard.URL() + "healthz"); err != nil {
		t.Fatalf("checkHealthAllowSelfSigned: %v", err)
	}
	if err := checkHealth(dashboard.URL() + "healthz"); err == nil {
		t.Fatal("default healthcheck accepted the self-signed certificate")
	}
	if code := runHealthcheckWithOptions(dashboard.URL()+"healthz", true); code != 0 {
		t.Fatalf("runHealthcheckWithOptions code = %d, want 0", code)
	}
	for _, name := range []string{"selfsigned.crt", "selfsigned.key"} {
		info, err := os.Stat(filepath.Join(app.DataDir(), "tls", name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", name, info.Mode().Perm())
		}
	}
}

func TestTLSTrustedProxyAppliedToAuthThrottle(t *testing.T) {
	app := newTestApp(t)
	setTrustedProxyOverrides(app, []string{"127.0.0.1/32"})
	t.Cleanup(func() { setTrustedProxyOverrides(app, nil) })
	if err := app.SetDashboardToken("test-dashboard-token-123"); err != nil {
		t.Fatalf("SetDashboardToken: %v", err)
	}
	handler := withDashboardAuth(app, newDashboardHandler(app, func() {}))

	// Six failed attempts behind a trusted proxy with distinct forwarded clients
	// should not lock the proxy address itself.
	for i := range 6 {
		request := httptest.NewRequest(http.MethodGet, "/api/state", nil)
		request.RemoteAddr = "127.0.0.1:8787"
		request.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('1'+i)))
		request.Header.Set("X-Dashboard-Token", "wrong-token")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i, recorder.Code)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	request.RemoteAddr = "127.0.0.1:8787"
	request.Header.Set("X-Forwarded-For", "203.0.113.99")
	request.Header.Set("X-Dashboard-Token", "test-dashboard-token-123")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("valid request status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}
