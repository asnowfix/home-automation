package follow

import (
	"strings"
	"testing"
)

func TestBuildBluFollowPayload(t *testing.T) {
	tests := []struct {
		name    string
		opts    bluFollowOptions
		want    map[string]any
		wantErr bool
	}{
		{
			name: "defaults: switch:0, auto_off=300, no illuminance bounds",
			opts: bluFollowOptions{
				switchID: "switch:0",
				autoOff:  300,
			},
			want: map[string]any{
				"switch_id": "switch:0",
				"auto_off":  300,
			},
		},
		{
			name: "explicit switch:1",
			opts: bluFollowOptions{
				switchID: "switch:1",
				autoOff:  300,
			},
			want: map[string]any{
				"switch_id": "switch:1",
				"auto_off":  300,
			},
		},
		{
			name: "numeric illuminance_max",
			opts: bluFollowOptions{
				switchID: "switch:0",
				autoOff:  300,
				illumMax: "50",
			},
			want: map[string]any{
				"switch_id":       "switch:0",
				"auto_off":        300,
				"illuminance_max": 50,
			},
		},
		{
			name: "decimal illuminance_max",
			opts: bluFollowOptions{switchID: "switch:0", autoOff: 300, illumMax: "50.5"},
			want: map[string]any{
				"switch_id":       "switch:0",
				"auto_off":        300,
				"illuminance_max": 50.5,
			},
		},
		{
			name:    "percentage illuminance_max returns error",
			opts:    bluFollowOptions{illumMax: "20%"},
			wantErr: true,
		},
		{
			name:    "percentage illuminance_min returns error",
			opts:    bluFollowOptions{illumMin: "20%"},
			wantErr: true,
		},
		{
			name: "illuminance_min set",
			opts: bluFollowOptions{
				switchID: "switch:0",
				autoOff:  300,
				illumMin: "5",
			},
			want: map[string]any{
				"switch_id":       "switch:0",
				"auto_off":        300,
				"illuminance_min": 5,
			},
		},
		{
			name: "next_switch set",
			opts: bluFollowOptions{
				switchID:      "switch:0",
				autoOff:       300,
				nextSwitch:    "switch:1",
				nextSwitchSet: true,
			},
			want: map[string]any{
				"switch_id":   "switch:0",
				"auto_off":    300,
				"next_switch": "switch:1",
			},
		},
		{
			name: "invalid illuminance_min returns error",
			opts: bluFollowOptions{
				illumMin: "notanumber",
			},
			wantErr: true,
		},
		{
			name:    "NaN illuminance_min returns error",
			opts:    bluFollowOptions{illumMin: "NaN"},
			wantErr: true,
		},
		{
			name:    "infinite illuminance_max returns error",
			opts:    bluFollowOptions{illumMax: "Inf"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildBluFollowPayload(tt.opts)
			if (err != nil) != tt.wantErr {
				t.Fatalf("buildBluFollowPayload() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			for k, wantV := range tt.want {
				gotV, ok := got[k]
				if !ok {
					t.Errorf("missing key %q in payload", k)
					continue
				}
				if gotV != wantV {
					t.Errorf("payload[%q] = %v (%T), want %v (%T)", k, gotV, gotV, wantV, wantV)
				}
			}
			for k := range got {
				if _, ok := tt.want[k]; !ok {
					t.Errorf("unexpected key %q in payload (value: %v)", k, got[k])
				}
			}
		})
	}
}

func TestParseIlluminanceValue(t *testing.T) {
	tests := []struct {
		value   string
		want    any
		wantErr bool
	}{
		{value: "", want: nil},
		{value: "  ", want: nil},
		{value: "0", want: 0},
		{value: "100", want: 100},
		{value: " 100 ", want: 100},
		{value: "50.5", want: 50.5},
		{value: "0%", wantErr: true},
		{value: "20%", wantErr: true},
		{value: "100%", wantErr: true},
		{value: "20% ", wantErr: true},
		{value: "NaN", wantErr: true},
		{value: "Inf", wantErr: true},
		{value: "-Inf", wantErr: true},
		{value: "+Infinity", wantErr: true},
		{value: "1e400", wantErr: true},
		{value: "abc", wantErr: true},
		{value: "20x", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, err := parseIlluminanceValue(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseIlluminanceValue(%q) error = %v, wantErr %v", tt.value, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("parseIlluminanceValue(%q) = %v (%T), want %v (%T)", tt.value, got, got, tt.want, tt.want)
			}
		})
	}
}

func TestNoUpperLimitNotice(t *testing.T) {
	if got := noUpperLimitNotice(map[string]any{"illuminance_max": 50}); got != "" {
		t.Errorf("notice with an upper limit = %q, want none", got)
	}
	if got := noUpperLimitNotice(map[string]any{}); !strings.Contains(got, "on at any brightness.") {
		t.Errorf("notice without bounds = %q", got)
	}
	if got := noUpperLimitNotice(map[string]any{"illuminance_min": 5}); !strings.Contains(got, "above 5 lux") {
		t.Errorf("notice with only a lower limit = %q", got)
	}
}
