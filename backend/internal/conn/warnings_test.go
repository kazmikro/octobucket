package conn

import (
	"testing"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/s3kind"
)

// An endpoint over plain http to a host not known to be local is saved only
// with the acknowledgement of the warning; loopback and private addresses
// (local MinIO, a NAS) and https need none.
func TestPlainHTTPNeedsAcknowledgement(t *testing.T) {
	tests := []struct {
		giveEndpoint string
		giveAck      bool
		wantRefused  bool
	}{
		{"http://s3.example.com", false, true},
		{"http://s3.example.com", true, false},
		{"http://localhost:9000", false, true},
		{"http://203.0.113.7:9000", false, true},
		{"http://[2001:db8::1]:9000", false, true},
		{"http://127.0.0.1:19000", false, false},
		{"http://[::1]:9000", false, false},
		{"http://10.1.2.3", false, false},
		{"http://172.16.0.5:9000", false, false},
		{"http://192.168.1.10:9000", false, false},
		{"http://[fd00::5]:9000", false, false},
		{"http://169.254.1.1", false, false},
		{"https://s3.example.com", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.giveEndpoint, func(t *testing.T) {
			m, err := Open(t.TempDir(), creds.NewMemory(), builtin.Registry())
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			in := minioInput("x", tt.giveEndpoint, map[string]*string{s3kind.SecretAccessKey: ptr("s")})
			if tt.giveAck {
				in.Acknowledged = []string{s3kind.WarningPlainHTTP}
			}
			c, err := m.Create(t.Context(), in)
			refused := kindOf(err) == "validation:endpoint/"+ProblemWarningUnacknowledged
			if refused != tt.wantRefused || (err != nil && !refused) {
				t.Fatalf("Create(%s, ack %v) = %v, want refused %v", tt.giveEndpoint, tt.giveAck, err, tt.wantRefused)
			}
			if tt.wantRefused {
				if len(m.List()) != 0 {
					t.Errorf("List() after a refused Create = %v, want none", m.List())
				}
				return
			}
			if _, err := m.Update(t.Context(), c.ID, in); err != nil {
				t.Errorf("Update(same settings) = %v, want saved", err)
			}
		})
	}

	m, err := Open(t.TempDir(), creds.NewMemory(), builtin.Registry())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := m.Create(t.Context(), minioInput("x", "https://s3.example.com",
		map[string]*string{s3kind.SecretAccessKey: ptr("s")}))
	if err != nil {
		t.Fatalf("Create(https): %v", err)
	}
	_, err = m.Update(t.Context(), c.ID, minioInput("x", "http://s3.example.com", nil))
	if kindOf(err) != "validation:endpoint/"+ProblemWarningUnacknowledged {
		t.Errorf("Update(to plain http) = %v, want refused without the acknowledgement", err)
	}
}
