package client

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProgressWriter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		total int64
		want  []int
	}{
		{name: "known size", total: 200, want: []int{25, 75}},
		{name: "unknown size", total: -1, want: []int{-1, -1}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := []int{}
			out := &bytes.Buffer{}
			w, ok := NewProgressWriter(out, tt.total, func(p Progress) {
				assert.NotEmpty(t, p.Text)
				got = append(got, p.Percent)
			}).(*progressWriter)
			require.True(t, ok)

			// Only a write a second after the last report makes another one.
			for _, elapsed := range []bool{true, false, true} {
				if elapsed {
					w.started = w.started.Add(-2 * time.Second)
					w.last = w.last.Add(-2 * time.Second)
				}

				n, err := w.Write(make([]byte, 50))
				require.NoError(t, err)
				require.Equal(t, 50, n)
			}

			assert.Equal(t, tt.want, got)
			assert.Equal(t, 150, out.Len())
		})
	}
}
