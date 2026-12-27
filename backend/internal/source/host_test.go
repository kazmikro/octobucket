package source

import (
	"testing"

	"octobucket/backend/internal/rpc"
)

func detailOf(err error) string {
	if err == nil {
		return ""
	}
	return rpc.AsError(err).Data.Detail
}

func TestNormalizeHost(t *testing.T) {
	tests := []struct {
		give       string
		want       string
		wantDetail string
	}{
		{give: " example.com ", want: "example.com"},
		{give: "192.0.2.1", want: "192.0.2.1"},
		{give: "[2001:db8::1]", want: "2001:db8::1"},
		{give: "2001:db8::1", want: "2001:db8::1"},
		{give: "", wantDetail: ProblemHostRequired},
		{give: "sftp://example.com", wantDetail: ProblemHostInvalid},
		{give: "example.com:22", wantDetail: ProblemHostInvalid},
		{give: "user@example.com", wantDetail: ProblemHostInvalid},
		{give: "example.com/path", wantDetail: ProblemHostInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.give, func(t *testing.T) {
			got, err := NormalizeHost("host", tt.give)
			if detailOf(err) != tt.wantDetail || (err == nil && got != tt.want) {
				t.Errorf("NormalizeHost(%q) = %q, %v; want %q, detail %q", tt.give, got, err, tt.want, tt.wantDetail)
			}
			if err != nil && rpc.AsError(err).Data.Field != "host" {
				t.Errorf("NormalizeHost(%q) field = %q, want host", tt.give, rpc.AsError(err).Data.Field)
			}
		})
	}
}

func TestCheckPort(t *testing.T) {
	for _, p := range []int{1, 22, 65535} {
		if err := CheckPort("port", p); err != nil {
			t.Errorf("CheckPort(%d) = %v", p, err)
		}
	}
	for _, p := range []int{0, -1, 65536} {
		re := rpc.AsError(CheckPort("port", p))
		if re.Data == nil || re.Data.Detail != ProblemPortInvalid || re.Data.Params["min"] != MinPort ||
			re.Data.Params["max"] != MaxPort {
			t.Errorf("CheckPort(%d) = %v, want %s with min and max", p, re, ProblemPortInvalid)
		}
	}
}
