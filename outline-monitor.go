package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	OutlineAccessFilename = "/opt/outline/access.txt"
	OutlineCheckPath      = "/access-keys"
	OutlineCheckInterval  = time.Minute

	PrometheusURL = "http://127.0.0.1:9090"
	// ISP list refresh cadence: the 2-week window changes slowly, so the
	// Prometheus query runs hourly instead of on the health check interval.
	ISPReportInterval = time.Hour
)

// promQuery runs a single PromQL instant query against Prometheus and
// returns the raw "data.result" array as JSON.
func promQuery(query string) (json.RawMessage, error) {
	endpoint := PrometheusURL + "/api/v1/query?query=" + url.QueryEscape(query)
	response, err := http.Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("error requesting Prometheus: %w", err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("error reading Prometheus response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Prometheus returned %s: %s", response.Status, strings.TrimSpace(string(body)))
	}

	var result struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("error parsing Prometheus response: %w", err)
	}
	if result.Status != "success" {
		return nil, fmt.Errorf("Prometheus query failed with status %q", result.Status)
	}
	return result.Data, nil
}

// promQueryLabels runs a PromQL instant query and returns the "asorg" label
// of each result series, unquoted.
func promQueryLabels(query string) ([]string, error) {
	data, err := promQuery(query)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("error parsing Prometheus result: %w", err)
	}

	isps := make([]string, 0, len(parsed.Result))
	for _, series := range parsed.Result {
		if asorg := series.Metric["asorg"]; asorg != "" {
			isps = append(isps, asorg)
		}
	}
	sort.Strings(isps)
	return isps, nil
}

// reportOutlineISPs queries the ISPs (by ASN) with shadowsocks tunnel
// traffic in the last 24 hours and 2 weeks, and records the lists as a
// status in the store.
func reportOutlineISPs(store *StatusStore) {
	const metric = "shadowsocks_tunnel_time_seconds_per_location"

	var b strings.Builder
	for _, window := range []string{"24h", "2w"} {
		isps, err := promQueryLabels(fmt.Sprintf(
			"group by (asorg) (increase(%s[%s])) > 0", metric, window))
		if err != nil {
			store.RecordError("ISPs", err)
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		if len(isps) == 0 {
			fmt.Fprintf(&b, "%s: none", window)
			continue
		}
		fmt.Fprintf(&b, "%s: %s", window, strings.Join(isps, ",\n"))
	}
	store.RecordStatus("Провайдеры", b.String())
}

// runOutlineISPReporter periodically reports the connected ISPs to the
// status store.
func runOutlineISPReporter(store *StatusStore) {
	reportOutlineISPs(store)

	ticker := time.NewTicker(ISPReportInterval)
	defer ticker.Stop()
	for range ticker.C {
		reportOutlineISPs(store)
	}
}

// outlineAccess holds the fields of the Outline access.txt file needed for
// the health check: the SHA-256 pin of the self-signed server certificate
// and the management API URL.
type outlineAccess struct {
	certSha256 string
	apiURL     *url.URL
}

// parseOutlineAccess reads the access.txt file. A missing file is reported
// as a nil access with a nil error, so the caller can skip the check; any
// other problem is fatal.
func parseOutlineAccess(path string) (*outlineAccess, error) {
	rawdata, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		log.Panicf("Error reading Outline access file %q: %v", path, err)
	}

	access := &outlineAccess{}
	for _, line := range strings.Split(string(rawdata), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch key {
		case "certSha256":
			access.certSha256 = strings.TrimSpace(value)
		case "apiUrl":
			parsed, err := url.Parse(strings.TrimSpace(value))
			if err != nil {
				log.Panicf("Error parsing apiUrl from Outline access file %q: %v", path, err)
			}
			access.apiURL = parsed
		}
	}

	if access.certSha256 == "" {
		log.Panicf("Outline access file %q has no certSha256", path)
	}
	if access.apiURL == nil {
		log.Panicf("Outline access file %q has no apiUrl", path)
	}

	return access, nil
}

// newOutlineClient builds an HTTP client that trusts the Outline server
// certificate only when its SHA-256 fingerprint matches the pin from
// access.txt. The certificate is self-signed, so the pin replaces the usual
// CA chain verification.
func newOutlineClient(pin string) (*http.Client, error) {
	pinnedCert := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return errors.New("Outline server sent no certificate")
				}
				fingerprint := sha256.Sum256(cs.PeerCertificates[0].Raw)
				if !strings.EqualFold(hex.EncodeToString(fingerprint[:]), pin) {
					return fmt.Errorf(
						"Outline server certificate fingerprint %x does not match the pinned %s",
						fingerprint, pin,
					)
				}
				return nil
			},
		},
	}

	return &http.Client{
		Transport: pinnedCert,
		Timeout:   time.Minute,
	}, nil
}

// checkOutlineHealth requests the access-keys endpoint through the pinned
// client. A 200 response means the service is healthy.
func checkOutlineHealth(client *http.Client, apiURL *url.URL) error {
	healthURL := *apiURL
	healthURL.Host = "127.0.0.1:" + healthURL.Port()
	healthURL.Path = strings.TrimSuffix(healthURL.Path, "/") + OutlineCheckPath

	response, err := client.Get(healthURL.String())
	if err != nil {
		return fmt.Errorf("error requesting Outline health endpoint: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("Outline health endpoint returned %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	// Drain the body so the connection can be reused.
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))

	return nil
}

// runOutlineMonitor periodically checks the Outline (Shadowsocks) health,
// logs the result, and reports failures to the error store. It panics when
// the access file exists but cannot be used.
func runOutlineMonitor(store *StatusStore) {
	access, err := parseOutlineAccess(OutlineAccessFilename)
	if err != nil {
		log.Panicf("Error parsing Outline access file: %v", err)
	}
	if access == nil {
		log.Printf("Outline access file %s not found, skipping Outline health check", OutlineAccessFilename)
		return
	}

	client, err := newOutlineClient(access.certSha256)
	if err != nil {
		log.Panicf("Error creating Outline health check client: %v", err)
	}

	ticker := time.NewTicker(OutlineCheckInterval)
	defer ticker.Stop()

	for {
		if err := checkOutlineHealth(client, access.apiURL); err != nil {
			log.Printf("Outline health check failed: %v", err)
			store.RecordError("outline", err)
		} else {
			log.Println("Outline health check: OK")
		}
		<-ticker.C
	}
}
