package testbench

import (
	"reflect"
	"testing"
)

func TestNormalizeConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   Config
		want Config
	}{
		{
			name: "defaults",
			want: Config{Clients: 8, Threads: 4, DurationSeconds: 180, WarmupSeconds: 30},
		},
		{
			name: "custom values stay",
			in:   Config{Clients: 32, Threads: 2, DurationSeconds: 60, WarmupSeconds: 10},
			want: Config{Clients: 32, Threads: 2, DurationSeconds: 60, WarmupSeconds: 10},
		},
		{
			name: "negative values fall back",
			in:   Config{Clients: -1, Threads: -1, DurationSeconds: -1, WarmupSeconds: -1},
			want: Config{Clients: 8, Threads: 4, DurationSeconds: 180, WarmupSeconds: 30},
		},
	}

	for _, tt := range tests {
		tc := tt
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := normalizeConfig(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
