package channel

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateRetention(t *testing.T) {
	tests := []struct {
		name      string
		retention bool
		days      int64
		wantErr   bool
	}{
		{name: "disabled with zero", retention: false, days: 0},
		{name: "disabled with positive", retention: false, days: 30},
		{name: "disabled with negative", retention: false, days: -1, wantErr: true},
		{name: "enabled with zero", retention: true, days: 0, wantErr: true},
		{name: "enabled with negative", retention: true, days: -1, wantErr: true},
		{name: "enabled with one", retention: true, days: 1},
		{name: "enabled with positive", retention: true, days: 30},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRetention(tt.retention, tt.days)
			if tt.wantErr {
				require.Error(t, err)
				require.True(t, errors.Is(err, ErrInvalidRetentionDays))
				return
			}
			require.NoError(t, err)
		})
	}
}
