package minio

import "testing"

func TestIsWrittenETag(t *testing.T) {
	const (
		written = "cc083e44dd20e314fdf94e63b4a345e8"
		other   = "99555051aa61d8e0f38e5de8374ee108"
		sealing = "20000f009375e9f11330fd4b244bd5f32a31faed559b24e17b2c7aa4e2656288"
	)
	tests := []struct {
		name        string
		giveHead    string
		giveWritten string
		want        bool
	}{
		{name: "same", giveHead: written, giveWritten: written, want: true},
		{
			name: "multipart", giveHead: "1cec8ed5ac6250faa6d81fb8ce272504-1",
			giveWritten: "1cec8ed5ac6250faa6d81fb8ce272504-1", want: true,
		},
		{name: "sealed", giveHead: sealing + written, giveWritten: written, want: true},
		{name: "sealed, another write", giveHead: sealing + other, giveWritten: written, want: false},
		{name: "another write", giveHead: other, giveWritten: written, want: false},
		{name: "suffix of another length", giveHead: sealing[:30] + written, giveWritten: written, want: false},
		{name: "not hex", giveHead: "zz" + sealing[2:] + written, giveWritten: written, want: false},
		{name: "empty written", giveHead: sealing + written, giveWritten: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (quirks{}).IsWrittenETag(tt.giveHead, tt.giveWritten); got != tt.want {
				t.Errorf("IsWrittenETag(%q, %q) = %t, want %t", tt.giveHead, tt.giveWritten, got, tt.want)
			}
		})
	}
}
