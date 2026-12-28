-- name: ListOIDCProviders :many
select *
from oidc_provider
where deleted_at is null
order by display_name, key;

-- name: ListEnabledOIDCProviders :many
select key, display_name
from oidc_provider
where enabled and deleted_at is null
order by display_name, key;

-- name: ListEnabledOIDCProviderRuntime :many
select *
from oidc_provider
where enabled and deleted_at is null
order by key;

-- name: GetOIDCProviderByID :one
select *
from oidc_provider
where id = $1 and deleted_at is null;

-- name: GetEnabledOIDCProviderByKey :one
select *
from oidc_provider
where key = $1 and enabled and deleted_at is null;

-- name: CreateOIDCProvider :one
insert into oidc_provider (
    id,
    key,
    display_name,
    issuer_url,
    client_id,
    client_secret_ciphertext,
    authorization_endpoint,
    token_endpoint,
    jwks_uri,
    allowed_email_domains,
    group_mapping,
    enabled,
    created_at,
    updated_at
) values (
    sqlc.arg(id),
    sqlc.arg(key),
    sqlc.arg(display_name),
    sqlc.arg(issuer_url),
    sqlc.arg(client_id),
    sqlc.arg(client_secret_ciphertext),
    sqlc.arg(authorization_endpoint),
    sqlc.arg(token_endpoint),
    sqlc.arg(jwks_uri),
    sqlc.arg(allowed_email_domains),
    coalesce(sqlc.arg(group_mapping)::jsonb, '{"enabled":false,"claimName":"","mappings":[]}'::jsonb),
    sqlc.arg(enabled),
    clock_timestamp(),
    clock_timestamp()
)
returning *;

-- name: UpdateOIDCProvider :one
update oidc_provider
set display_name = sqlc.arg(display_name),
    issuer_url = sqlc.arg(issuer_url),
    client_id = sqlc.arg(client_id),
    client_secret_ciphertext = sqlc.arg(client_secret_ciphertext),
    authorization_endpoint = sqlc.arg(authorization_endpoint),
    token_endpoint = sqlc.arg(token_endpoint),
    jwks_uri = sqlc.arg(jwks_uri),
    allowed_email_domains = sqlc.arg(allowed_email_domains),
    group_mapping = coalesce(sqlc.arg(group_mapping)::jsonb, '{"enabled":false,"claimName":"","mappings":[]}'::jsonb),
    enabled = sqlc.arg(enabled),
    updated_at = clock_timestamp()
where id = sqlc.arg(id)
  and updated_at = sqlc.arg(expected_updated_at)
  and deleted_at is null
  and (
    (issuer_url = sqlc.arg(issuer_url) and client_id = sqlc.arg(client_id))
    or not exists (
      select 1
      from external_identity
      where external_identity.provider_id = oidc_provider.id
    )
  )
returning *;

-- name: SoftDeleteOIDCProvider :one
update oidc_provider
set enabled = false,
    group_mapping = '{"enabled":false,"claimName":"","mappings":[]}'::jsonb,
    deleted_at = clock_timestamp(),
    updated_at = clock_timestamp()
where id = sqlc.arg(id)
  and updated_at = sqlc.arg(expected_updated_at)
  and deleted_at is null
returning *;

-- name: CreateOIDCLoginAttempt :exec
insert into oidc_login_attempt (
    state_hash,
    provider_id,
    nonce_hash,
    browser_binding_hash,
    verifier_ciphertext,
    return_path,
    expires_at,
    created_at
) values (
    sqlc.arg(state_hash),
    sqlc.arg(provider_id),
    sqlc.arg(nonce_hash),
    sqlc.arg(browser_binding_hash),
    sqlc.arg(verifier_ciphertext),
    sqlc.arg(return_path),
    sqlc.arg(expires_at),
    clock_timestamp()
);

-- name: ConsumeOIDCLoginAttempt :one
delete from oidc_login_attempt
where state_hash = sqlc.arg(state_hash)
  and browser_binding_hash = sqlc.arg(browser_binding_hash)
returning *;

-- name: DeleteExpiredOIDCLoginAttempts :execrows
with expired as (
    select state_hash
    from oidc_login_attempt
    where expires_at <= clock_timestamp()
    order by expires_at, state_hash
    limit sqlc.arg(batch_size)
    for update skip locked
)
delete from oidc_login_attempt
using expired
where oidc_login_attempt.state_hash = expired.state_hash;

-- name: LockExternalIdentityKey :exec
select pg_advisory_xact_lock(hashtextextended($1, 0));

-- name: GetExternalIdentityUser :one
select app_user.id::text as user_id,
    app_user.username,
    app_user.nickname,
    app_user.status,
    app_user.deleted_at,
    user_group.key as group_key,
    user_group.permissions
from external_identity
join app_user on app_user.id = external_identity.user_id
join user_group on user_group.id = app_user.group_id
where external_identity.provider_id = sqlc.arg(provider_id)
  and external_identity.subject = sqlc.arg(subject);

-- name: CreateOIDCUser :one
insert into app_user (
    id,
    username,
    password_hash,
    nickname,
    group_id,
    status,
    builtin,
    created_at,
    updated_at
)
select sqlc.arg(id),
    sqlc.arg(username),
    null,
    sqlc.arg(nickname),
    user_group.id,
    'active',
    false,
    clock_timestamp(),
    clock_timestamp()
from user_group
where user_group.key = 'user' and user_group.builtin
returning id;

-- name: CreateExternalIdentity :exec
insert into external_identity (provider_id, subject, user_id, created_at, last_login_at)
values (sqlc.arg(provider_id), sqlc.arg(subject), sqlc.arg(user_id), clock_timestamp(), clock_timestamp());

-- name: TouchExternalIdentity :exec
update external_identity
set last_login_at = clock_timestamp()
where provider_id = sqlc.arg(provider_id) and subject = sqlc.arg(subject);

-- name: GetEnabledOIDCProviderForUpdateByKey :one
select * from oidc_provider
where key = $1 and enabled and deleted_at is null
for update;

-- name: ValidateOIDCGroupMappingTargets :one
with requested as materialized (
    select distinct unnest(sqlc.arg(group_keys)::text[]) as key
), targets as materialized (
    select user_group.key, user_group.builtin, user_group.permissions
    from user_group
    join requested on requested.key = user_group.key
    order by user_group.key for share
)
select count(*) = (select count(*) from requested)
    and coalesce(bool_and(not builtin
        and key ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
        and key <> '00000000-0000-0000-0000-000000000000'
        and jsonb_typeof(permissions) = 'array'
        and not permissions ?| array['domain:manage','system:manage','admin:access',
            'statistics:read_all','statistics:export_visits','audit:read','audit:export',
            'short_link:read_all','short_link:update_all','short_link:delete_all']), true)::boolean as valid
from targets;

-- name: DeleteOIDCIdentityGroupMembershipsForIdentity :execrows
delete from oidc_identity_group_membership
where provider_id = sqlc.arg(provider_id) and subject = sqlc.arg(subject);

-- name: CreateOIDCIdentityGroupMembership :execrows
insert into oidc_identity_group_membership (provider_id, subject, user_group_id)
select sqlc.arg(provider_id), sqlc.arg(subject), user_group.id
from user_group
join oidc_provider_group_mapping_target target on target.user_group_id = user_group.id
where user_group.key = sqlc.arg(group_key)::text
    and not user_group.builtin and target.provider_id = sqlc.arg(provider_id);
