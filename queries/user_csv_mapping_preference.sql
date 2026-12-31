-- name: ShareCSVMappingPreferenceUser :one
select id, group_id, status, builtin, deleted_at from app_user where id=$1 for share;

-- name: LockCSVMappingPreferenceUser :one
select id, group_id, status, builtin, deleted_at from app_user where id=$1 for update;

-- name: GetUserCSVMappingPreference :one
select * from user_csv_mapping_preference where user_id=$1 for share;

-- name: LockUserCSVMappingPreference :one
select * from user_csv_mapping_preference where user_id=$1 for update;

-- name: SaveUserCSVMappingPreference :one
insert into user_csv_mapping_preference(user_id,column_count,target,title,tags,custom_slug,redirect_mode,expires_at,max_visits,intermediate_delay_seconds)
select sqlc.arg(user_id)::uuid,sqlc.narg(column_count)::smallint,sqlc.narg(target)::smallint,sqlc.narg(title)::smallint,sqlc.narg(tags)::smallint,sqlc.narg(custom_slug)::smallint,sqlc.narg(redirect_mode)::smallint,sqlc.narg(expires_at)::smallint,sqlc.narg(max_visits)::smallint,sqlc.narg(intermediate_delay_seconds)::smallint
where sqlc.narg(expected_updated_at)::timestamptz is null
   or exists(select 1 from user_csv_mapping_preference where user_id=sqlc.arg(user_id))
on conflict(user_id) do update
set column_count=excluded.column_count,target=excluded.target,title=excluded.title,tags=excluded.tags,
    custom_slug=excluded.custom_slug,redirect_mode=excluded.redirect_mode,expires_at=excluded.expires_at,
    max_visits=excluded.max_visits,intermediate_delay_seconds=excluded.intermediate_delay_seconds,
    updated_at=greatest(clock_timestamp(),user_csv_mapping_preference.updated_at+interval '1 microsecond')
where sqlc.narg(expected_updated_at)::timestamptz is not null
  and user_csv_mapping_preference.updated_at=sqlc.narg(expected_updated_at)::timestamptz
returning *;
