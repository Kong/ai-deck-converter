//go:build e2e

package e2e

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	// konnectPrincipalID is the Kong Identity principal that the identity mock
	// returns. The budget query's subject is principal/<id>.
	konnectPrincipalID = "11111111-1111-4111-8111-111111111111"
	clusterKeyBits     = 2048
	certSerialBits     = 62
	certLifetime       = 24 * time.Hour
	readHeaderTimeout  = 30 * time.Second
	logTailLines       = 200
)

// budgetCPMock stands in for the Konnect control plane's budget status
// endpoint. The ai-budget-status plugin posts the query over TLS with the
// cluster certificate, so the mock serves TLS and the gateway trusts its
// certificate.
type budgetCPMock struct {
	// URL is host:port as the gateway sees it, without a scheme.
	URL string
	// Cert and Key are the PEM files mounted into the gateway.
	Cert string
	Key  string

	mu      sync.Mutex
	queries []map[string]any
}

func startBudgetCPMock(t *testing.T) *budgetCPMock {
	t.Helper()
	m := &budgetCPMock{}
	dir := filepath.Join(repoRoot(t), "e2e", "artifacts", sanitize(t.Name()))
	certPEM, keyPEM := selfSignedClusterCert(t)
	m.Cert = filepath.Join(dir, "cluster.crt")
	m.Key = filepath.Join(dir, "cluster.key")
	writeFile(t, m.Cert, string(certPEM))
	writeFile(t, m.Key, string(keyPEM))

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ai-cost-management/budget-status/query", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		m.queries = append(m.queries, body)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/budget-status+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"as_of":       time.Now().UTC().Format(time.RFC3339),
			"age_seconds": 0,
			"principal":   map[string]any{"id": "principal/" + konnectPrincipalID},
			"currency":    "USD",
			"budgets":     []any{},
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		// The websocket control-plane connection lands here and retries.
		http.Error(w, "not found", http.StatusNotFound)
	})

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("loading the cluster certificate: %v", err)
	}
	listener, err := net.Listen("tcp", "0.0.0.0:0") //nolint:gosec // the gateway container dials the mock.
	if err != nil {
		t.Fatalf("allocating the control plane mock port: %v", err)
	}
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}},
	}
	go func() { _ = server.ServeTLS(listener, "", "") }()
	t.Cleanup(func() { _ = server.Close() })

	m.URL = fmt.Sprintf("host.docker.internal:%d", listener.Addr().(*net.TCPAddr).Port)
	return m
}

// querySubjects returns the subject of every budget query, in arrival order.
func (m *budgetCPMock) querySubjects() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	subjects := make([]string, len(m.queries))
	for i, q := range m.queries {
		subject, _ := q["subject"].(string)
		subjects[i] = subject
	}
	return subjects
}

// selfSignedClusterCert returns a PEM certificate and key for the control
// plane host the gateway contacts.
func selfSignedClusterCert(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, clusterKeyBits)
	if err != nil {
		t.Fatalf("generating the cluster key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<certSerialBits))
	if err != nil {
		t.Fatalf("generating the certificate serial: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "host.docker.internal"},
		DNSNames:              []string{"host.docker.internal"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(certLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("creating the cluster certificate: %v", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM
}

// konnectEnv returns the gateway environment for a Konnect-mode data plane
// that still loads its declarative config.
func konnectEnv(cp *budgetCPMock, identityURL string) []string {
	return []string{
		"KONG_KONNECT_MODE=on",
		"KONG_ROLE=data_plane",
		"KONG_CLUSTER_CONTROL_PLANE=" + cp.URL,
		"KONG_CLUSTER_CERT=/kong/cluster.crt",
		"KONG_CLUSTER_CERT_KEY=/kong/cluster.key",
		"KONG_CLUSTER_MTLS=pki",
		"KONG_LUA_SSL_TRUSTED_CERTIFICATE=/kong/cluster.crt",
		"KONG_IDENTITY_SERVICE=" + identityURL,
	}
}

// konnectRunArgs mounts the cluster certificate into the gateway.
func konnectRunArgs(cp *budgetCPMock) []string {
	return []string{
		"-v", cp.Cert + ":/kong/cluster.crt:ro,Z",
		"-v", cp.Key + ":/kong/cluster.key:ro,Z",
	}
}

// waitReadyProxy waits until the proxy answers a request. Konnect mode keeps
// the Admin API on the container loopback, so the admin readiness check does
// not apply.
func (g *Gateway) waitReadyProxy() {
	g.t.Helper()
	deadline := time.Now().Add(readyTimeout)
	for {
		if status, _, _ := httpGet(g.ProxyURL() + "/"); status != 0 {
			return
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("gateway answered no request on the proxy within %s\n%s", readyTimeout, g.logs(logTailLines))
		}
		time.Sleep(readyPollPeriod)
	}
}

// idpFetchedJWKS reports whether idp answered a JWKS request.
func idpFetchedJWKS(idp *idpMock) bool {
	for _, hit := range idp.hitPaths() {
		if hit == "/jwks" {
			return true
		}
	}
	return false
}
