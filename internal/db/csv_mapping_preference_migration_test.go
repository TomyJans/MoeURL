package db_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// TestCSVMappingPreferenceMigration protects typed constraints and the explicitly destructive Down.
func TestCSVMappingPreferenceMigration(t *testing.T) {
	ctx := t.Context()
	database := migrationTestDatabase(t, ctx)
	dir := filepath.Join("..", "..", "migrations")
	require.NoError(t, goose.UpTo(database, dir, 53))
	insertUserGroups(t, ctx, database)
	var before, after string
	const snapshot = `select jsonb_agg(to_jsonb(u) order by id)::text from app_user u`
	require.NoError(t, database.QueryRowContext(ctx, snapshot).Scan(&before))
	require.NoError(t, goose.Up(database, dir))
	require.NoError(t, database.QueryRowContext(ctx, snapshot).Scan(&after))
	require.Equal(t, before, after)
	var count int
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from user_csv_mapping_preference`).Scan(&count))
	require.Zero(t, count)
	_, err := database.ExecContext(ctx, `insert into user_csv_mapping_preference(user_id,column_count,target,title,tags,custom_slug,redirect_mode,expires_at,max_visits,intermediate_delay_seconds) values('00000000-0000-0000-0000-000000000201',8,0,1,2,3,4,5,6,7)`)
	require.NoError(t, err)
	fields := []string{"target", "title", "tags", "custom_slug", "redirect_mode", "expires_at", "max_visits", "intermediate_delay_seconds"}
	for _, field := range fields {
		for _, value := range []string{"-1", "8"} {
			_, err = database.ExecContext(ctx, fmt.Sprintf(`update user_csv_mapping_preference set %s=%s`, field, value))
			var pgErr *pgconn.PgError
			require.True(t, errors.As(err, &pgErr), field+value)
			require.Equal(t, "23514", pgErr.Code)
		}
	}
	for i := range fields {
		for j := i + 1; j < len(fields); j++ {
			_, err = database.ExecContext(ctx, fmt.Sprintf(`update user_csv_mapping_preference set %s=%s`, fields[i], fields[j]))
			var pgErr *pgconn.PgError
			require.True(t, errors.As(err, &pgErr))
			require.Equal(t, "23514", pgErr.Code)
		}
	}
	for _, tc := range []struct{ statement, code string }{
		{`update user_csv_mapping_preference set column_count=null`, "23514"},
		{`update user_csv_mapping_preference set column_count=0`, "23514"},
		{`update user_csv_mapping_preference set column_count=9`, "23514"},
		{`update user_csv_mapping_preference set target=null`, "23514"},
		{`update user_csv_mapping_preference set schema_version=2`, "23514"},
		{`update user_csv_mapping_preference set schema_version=null`, "23502"},
		{`update user_csv_mapping_preference set updated_at=null`, "23502"},
		{`insert into user_csv_mapping_preference(user_id) values('00000000-0000-0000-0000-000000000201')`, "23505"},
		{`insert into user_csv_mapping_preference(user_id) values('00000000-0000-0000-0000-000000000299')`, "23503"},
	} {
		_, err = database.ExecContext(ctx, tc.statement)
		var pgErr *pgconn.PgError
		require.True(t, errors.As(err, &pgErr), tc.statement)
		require.Equal(t, tc.code, pgErr.Code)
	}
	_, err = database.ExecContext(ctx, `insert into user_csv_mapping_preference(user_id) values('00000000-0000-0000-0000-000000000202'); delete from app_user where username='bob'`)
	require.NoError(t, err)
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from user_csv_mapping_preference`).Scan(&count))
	require.Equal(t, 1, count)
	// Reinsert the account before checking that Down changes only the new table.
	_, err = database.ExecContext(ctx, `insert into app_user(id,username,password_hash,nickname,group_id,status,builtin,created_at,updated_at) values('00000000-0000-0000-0000-000000000202','bob','hash','Bob','00000000-0000-0000-0000-000000000002','active',false,now(),now())`)
	require.NoError(t, err)
	require.NoError(t, database.QueryRowContext(ctx, snapshot).Scan(&before))
	require.NoError(t, goose.DownTo(database, dir, 53))
	assertRelationExists(t, ctx, database, "user_csv_mapping_preference", false)
	require.NoError(t, database.QueryRowContext(ctx, snapshot).Scan(&after))
	require.Equal(t, before, after)
	require.NoError(t, goose.Up(database, dir))
	require.NoError(t, database.QueryRowContext(ctx, `select count(*) from user_csv_mapping_preference`).Scan(&count))
	require.Zero(t, count)
}
