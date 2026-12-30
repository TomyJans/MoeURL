package shortlink_test

import (
	"context"
	"testing"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
	"github.com/TomyJan/MoeURL/internal/permission"
	"github.com/TomyJan/MoeURL/internal/shortlink"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

type selectionReadFailureResolver struct {
	pool     *pgxpool.Pool
	delegate permission.Resolver
}

func (r selectionReadFailureResolver) Resolve(ctx context.Context, key string) (permission.Snapshot, error) {
	return r.delegate.Resolve(ctx, key)
}

func (r selectionReadFailureResolver) ResolveAccountIn(ctx context.Context, database sqlc.DBTX, id string) (permission.Snapshot, error) {
	grants, err := permission.ResolveForAccountIn(ctx, database, r.delegate, id, "user")
	if err != nil {
		return grants, err
	}
	_, err = r.pool.Exec(ctx, `alter table short_link rename column title to selection_title_unavailable`)
	return grants, err
}

func TestSelectionUsesCurrentFiltersAndAuthorizationScope(t *testing.T) {
	pool, service, admin, owner, other, transfer := transferFixture(t)
	ctx := t.Context()
	first := insertStoredShortLink(t, ctx, pool, owner.ID, "selectionfirst", "https://example.com/first", "active", false)
	second := insertStoredShortLink(t, ctx, pool, owner.ID, "selectionsecond", "https://example.com/second", "disabled", false)
	foreign := insertStoredShortLink(t, ctx, pool, other.ID, "selectionforeign", "https://example.com/foreign", "active", false)
	_, err := pool.Exec(ctx, `update short_link set note=case when id=$1 then 'matching-private-word' else '' end, title=case when id=$1 then 'Filter title' else 'Other' end, tags=case when id=$1 then array['focus']::text[] else '{}'::text[] end, created_at=case when id=$1 then '2026-11-01'::timestamptz else '2026-11-02'::timestamptz end where id in ($1,$2,$3,$4)`, first, second, foreign, transfer.ID)
	require.NoError(t, err)
	input := shortlink.SelectionInput{ListExportInput: shortlink.ListExportInput{Status: "active", Query: "Filter", Tag: "focus", NoteStatus: "present"}, NoteQuery: "PRIVATE-WORD"}
	own, err := service.SelectOwn(ctx, owner, input)
	require.NoError(t, err)
	require.Len(t, own.Items, 1)
	require.Equal(t, first, own.Items[0].ID)
	require.Nil(t, own.Items[0].Owner)
	all, err := service.SelectAdmin(ctx, admin, input)
	require.NoError(t, err)
	require.Len(t, all.Items, 1)
	require.Equal(t, owner.ID, all.Items[0].Owner.ID)
	require.Equal(t, owner.Username, all.Items[0].Owner.Username)
	require.Equal(t, owner.Nickname, all.Items[0].Owner.Nickname)

	otherResult, err := service.SelectOwn(ctx, other, shortlink.SelectionInput{})
	require.NoError(t, err)
	for _, item := range otherResult.Items {
		require.NotEqual(t, first, item.ID)
	}
}

func TestSelectionRejectsInvalidFiltersAndCancelledReads(t *testing.T) {
	_, service, _, owner, _, _ := transferFixture(t)
	for _, input := range []shortlink.SelectionInput{
		{ListExportInput: shortlink.ListExportInput{Status: "invalid"}},
		{ListExportInput: shortlink.ListExportInput{Query: "\x00"}},
		{ListExportInput: shortlink.ListExportInput{NoteStatus: "invalid"}},
		{NoteQuery: "\x00"},
	} {
		_, err := service.SelectOwn(t.Context(), owner, input)
		require.Error(t, err)
	}
	invalidActor := owner
	invalidActor.ID = "invalid"
	_, err := service.SelectOwn(t.Context(), invalidActor, shortlink.SelectionInput{})
	require.ErrorIs(t, err, shortlink.ErrPermissionDenied)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = service.SelectOwn(ctx, owner, shortlink.SelectionInput{})
	require.Error(t, err)
}

func TestSelectionReturnsReadFailureWithoutPartialSnapshot(t *testing.T) {
	pool, _, _, owner, _, _ := transferFixture(t)
	service := shortlink.NewService(pool, selectionReadFailureResolver{pool: pool, delegate: permission.NewDatabaseService(pool)})
	defer func() {
		_, err := pool.Exec(t.Context(), `alter table short_link rename column selection_title_unavailable to title`)
		require.NoError(t, err)
	}()
	result, err := service.SelectOwn(t.Context(), owner, shortlink.SelectionInput{})
	require.Error(t, err)
	require.Empty(t, result.Items)
}

func TestSelectionRejectsEntireResultAboveOneHundred(t *testing.T) {
	pool, service, _, owner, _, _ := transferFixture(t)
	_, err := pool.Exec(t.Context(), `insert into short_link(id,owner_id,domain_id,slug,target_url,status,created_at,updated_at) select gen_random_uuid(),$1,d.id,'selection-bound-'||n,'https://example.com','active',now(),now() from domain d cross join generate_series(1,101) as n where d.is_default and d.enabled`, owner.ID)
	require.NoError(t, err)
	result, err := service.SelectOwn(t.Context(), owner, shortlink.SelectionInput{})
	require.ErrorIs(t, err, shortlink.ErrSelectionLimit)
	require.Empty(t, result.Items)
}
