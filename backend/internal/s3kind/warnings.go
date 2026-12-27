package s3kind

import (
	"encoding/json"
	"net/netip"
	"net/url"

	"octobucket/backend/internal/source"
)

// Warnings of S3 settings.
const (
	// WarningPlainHTTP: an http:// endpoint. The access key ID, a session
	// token, the signed (replayable) requests and all data travel
	// unencrypted; saving needs an acknowledgement unless the host is a
	// loopback or private address.
	WarningPlainHTTP = "plainHttp"
	// WarningInsecureTLS: the server's certificate is not verified.
	WarningInsecureTLS = "insecureTls"
	// WarningInsecureTLSKeys: as WarningInsecureTLS, where the provider
	// takes customer keys (SSE-C): they would go to a server whose identity
	// is not verified.
	WarningInsecureTLSKeys = "insecureTlsCustomerKeys"
)

var _ source.WarningsKind = Kind{}

func (Kind) WarningCodes() []string {
	return []string{WarningPlainHTTP, WarningInsecureTLS, WarningInsecureTLSKeys}
}

func (Kind) Warnings(p source.Provider, settings json.RawMessage) []source.Warning {
	s, err := DecodeSettings(settings)
	if err != nil {
		return nil
	}
	var out []source.Warning
	if u, err := url.Parse(s.Endpoint); err == nil && u.Scheme == "http" && u.Host != "" {
		out = append(out, source.Warning{Code: WarningPlainHTTP, Field: "endpoint",
			NeedsAck: !KnownLocal(u.Hostname())})
	}
	if s.InsecureTLS {
		out = append(out, source.Warning{Code: WarningInsecureTLS, Field: "insecureTls"})
		if takesCustomerKeys(p) {
			out = append(out, source.Warning{Code: WarningInsecureTLSKeys, Field: "insecureTls"})
		}
	}
	return out
}

// KnownLocal: the host is an IP address of this machine (loopback) or of a
// private or link-local network. A host name is not known to be local: what
// it resolves to can change.
func KnownLocal(host string) bool {
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

func takesCustomerKeys(p source.Provider) bool {
	for _, f := range p.Matrix() {
		if f.ID == source.FeatureSSEC {
			return f.Status != source.StatusUnsupported
		}
	}
	return false
}
