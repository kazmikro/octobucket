package screensaver

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestActive(t *testing.T) {
	tests := []struct {
		name string
		give *dbus.Signal
		want bool
	}{
		{"locked", &dbus.Signal{Name: iface + "." + member, Body: []any{true}}, true},
		{"unlocked", &dbus.Signal{Name: iface + "." + member, Body: []any{false}}, false},
		{"other signal", &dbus.Signal{Name: iface + ".WakeUpScreen", Body: []any{true}}, false},
		{"bad body", &dbus.Signal{Name: iface + "." + member, Body: []any{"true"}}, false},
		{"no body", &dbus.Signal{Name: iface + "." + member}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := active(tt.give); got != tt.want {
				t.Errorf("active(%v) = %v, want %v", tt.give, got, tt.want)
			}
		})
	}
}
