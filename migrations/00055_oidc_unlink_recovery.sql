-- +goose Up
create table oidc_unlink_recovery (
    operation_id uuid primary key,
    user_id uuid not null references app_user(id),
    state text not null check (state in ('pending', 'completed')),
    created_at timestamptz not null,
    expires_at timestamptz not null,
    completed_at timestamptz,
    check (expires_at > created_at),
    check ((state = 'pending' and completed_at is null) or (state = 'completed' and completed_at is not null))
);
create index oidc_unlink_recovery_owner_idx on oidc_unlink_recovery (user_id, created_at);
create index oidc_unlink_recovery_pending_expiry_idx on oidc_unlink_recovery (expires_at) where state = 'pending';
create index oidc_unlink_recovery_completed_idx on oidc_unlink_recovery (completed_at) where state = 'completed';

-- +goose Down
lock table oidc_unlink_recovery in access exclusive mode;
-- +goose StatementBegin
do $$
begin
    if exists (select 1 from oidc_unlink_recovery) then
        raise exception 'cannot drop oidc_unlink_recovery with recovery records';
    end if;
end $$;
-- +goose StatementEnd
drop table oidc_unlink_recovery;
