package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type serverOptions struct {
	TLSCertPath    string
	TLSKeyPath     string
	TLSSelfSigned  bool
	TrustedProxies []string
}

var appTrustedProxyOverrides sync.Map // map[*App][]string

func setTrustedProxyOverrides(app *App, proxies []string) {
	normalized := normalizeTrustedProxies(proxies)
	if len(normalized) == 0 {
		appTrustedProxyOverrides.Delete(app)
		return
	}
	appTrustedProxyOverrides.Store(app, normalized)
}

func (a *App) effectiveTrustedProxies() []string {
	var combined []string
	if value, ok := appTrustedProxyOverrides.Load(a); ok {
		combined = append(combined, value.([]string)...)
	}
	if a != nil {
		cfg := a.ConfigSnapshot()
		combined = append(combined, cfg.Settings.TrustedProxies...)
	}
	return normalizeTrustedProxies(combined)
}

// parseTrustedProxiesFlag validates the comma-separated --trusted-proxies flag.
func parseTrustedProxiesFlag(raw string) ([]string, error) {
	values := strings.Split(raw, ",")
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		entry, err := normalizeProxyEntry(value)
		if err != nil {
			return nil, fmt.Errorf("invalid --trusted-proxies entry %q: use an IP address or CIDR range", value)
		}
		normalized = append(normalized, entry)
	}
	return normalizeTrustedProxies(normalized), nil
}

func parseIPText(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	value = strings.Trim(value, "[]")
	ip := net.ParseIP(value)
	if ip == nil {
		return ""
	}
	return ip.String()
}

func remoteIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return parseIPText(host)
	}
	return parseIPText(remoteAddr)
}

func ipMatchesTrusted(ip string, trusted []string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, entry := range trusted {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			_, network, err := net.ParseCIDR(entry)
			if err == nil && network.Contains(parsed) {
				return true
			}
			continue
		}
		if candidate := net.ParseIP(entry); candidate != nil && candidate.Equal(parsed) {
			return true
		}
	}
	return false
}

// clientIP returns the caller address. X-Forwarded-For is honored only when
// the direct peer is a trusted proxy; the chain is walked right-to-left,
// skipping trusted proxies, so the first untrusted hop is the client.
func clientIP(r *http.Request, trusted []string) string {
	remote := remoteIP(r.RemoteAddr)
	if remote == "" {
		return strings.TrimSpace(r.RemoteAddr)
	}
	if !ipMatchesTrusted(remote, trusted) {
		return remote
	}
	headers := r.Header.Values("X-Forwarded-For")
	if len(headers) == 0 {
		return remote
	}
	var chain []string
	for _, header := range headers {
		for _, part := range strings.Split(header, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				chain = append(chain, trimmed)
			}
		}
	}
	if len(chain) == 0 {
		return remote
	}
	for i := len(chain) - 1; i >= 0; i-- {
		candidate := parseIPText(chain[i])
		if candidate == "" {
			// A malformed forwarded chain cannot be trusted; fall back to the peer.
			return remote
		}
		if !ipMatchesTrusted(candidate, trusted) {
			return candidate
		}
	}
	return parseIPText(chain[0])
}

func generateSelfSignedCert() ([]byte, []byte, error) {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("could not generate the TLS private key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, fmt.Errorf("could not generate the TLS certificate serial: %w", err)
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Twitch Live Notifier Local",
			Organization: []string{"Twitch Live Notifier"},
		},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return nil, nil, fmt.Errorf("could not create the TLS certificate: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		return nil, nil, fmt.Errorf("could not encode the TLS private key: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

func ensureSelfSignedCert(configDir string) (string, string, error) {
	dir := filepath.Join(configDir, "tls")
	certPath := filepath.Join(dir, "selfsigned.crt")
	keyPath := filepath.Join(dir, "selfsigned.key")
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		return certPath, keyPath, nil
	}
	certPEM, keyPEM, err := generateSelfSignedCert()
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("could not create the TLS folder: %w", err)
	}
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("could not save the TLS certificate: %w", err)
	}
	if err := os.Chmod(certPath, 0o600); err != nil {
		return "", "", fmt.Errorf("could not protect the TLS certificate: %w", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("could not save the TLS private key: %w", err)
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		return "", "", fmt.Errorf("could not protect the TLS private key: %w", err)
	}
	return certPath, keyPath, nil
}

func validateTLSOptions(options serverOptions) error {
	cert := strings.TrimSpace(options.TLSCertPath)
	key := strings.TrimSpace(options.TLSKeyPath)
	if (cert == "") != (key == "") {
		return errors.New("both --tls-cert and --tls-key are required to enable HTTPS")
	}
	if options.TLSSelfSigned && cert != "" {
		return errors.New("choose either --tls-cert/--tls-key or --tls-self-signed, not both")
	}
	return nil
}

// checkHealthAllowSelfSigned probes a health URL while accepting the local
// self-signed certificate. It is only used when --tls-self-signed is active.
func checkHealthAllowSelfSigned(rawURL string) error {
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // explicit local self-signed health check
		},
	}
	response, err := client.Get(rawURL)
	if err != nil {
		return fmt.Errorf("could not reach the dashboard: %w", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	if response.StatusCode != http.StatusOK {
		message := strings.TrimSpace(string(body))
		if message != "" {
			return fmt.Errorf("dashboard returned HTTP %d: %s", response.StatusCode, truncateText(message, 200))
		}
		return fmt.Errorf("dashboard returned HTTP %d", response.StatusCode)
	}
	return nil
}

func runHealthcheckWithOptions(rawURL string, allowSelfSigned bool) int {
	var err error
	if allowSelfSigned {
		err = checkHealthAllowSelfSigned(rawURL)
	} else {
		err = checkHealth(rawURL)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "unhealthy: "+err.Error())
		return 1
	}
	fmt.Println("healthy")
	return 0
}
