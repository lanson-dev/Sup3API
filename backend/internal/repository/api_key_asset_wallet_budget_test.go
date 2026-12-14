//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyRepositoryAssetWalletBudget(t *testing.T) {
	for _, tt := range []struct {
		name    string
		flags   [4]bool
		want    error
		missing bool
	}{
		{name: "capacity remains"},
		{name: "quota exhausted", flags: [4]bool{true}, want: service.ErrAPIKeyQuotaExhausted},
		{name: "five hours", flags: [4]bool{false, true}, want: service.ErrAPIKeyRateLimit5hExceeded},
		{name: "daily", flags: [4]bool{false, false, true}, want: service.ErrAPIKeyRateLimit1dExceeded},
		{name: "weekly", flags: [4]bool{false, false, false, true}, want: service.ErrAPIKeyRateLimit7dExceeded},
		{name: "missing key", missing: true, want: service.ErrAPIKeyNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			query := mock.ExpectQuery("SELECT.*k.quota_used\\+h.reserved.*INTERVAL '5 hours'.*INTERVAL '24 hours'.*INTERVAL '7 days'.*SUM\\(reserved\\).*sup3_asset_holds.*k.deleted_at IS NULL").WithArgs(int64(2))
			if tt.missing {
				query.WillReturnError(sql.ErrNoRows)
			} else {
				query.WillReturnRows(sqlmock.NewRows([]string{"quota", "5h", "1d", "7d"}).AddRow(tt.flags[0], tt.flags[1], tt.flags[2], tt.flags[3]))
			}
			err = (&apiKeyRepository{sql: db}).CheckAssetWalletKeyBudget(context.Background(), 2)
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
