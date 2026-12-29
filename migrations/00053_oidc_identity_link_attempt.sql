-- +goose Up
-- +goose StatementBegin
create table oidc_identity_link_attempt (
    state_hash bytea primary key,
    provider_id uuid not null references oidc_provider(id) on delete cascade,
    provider_updated_at timestamptz not null,
    user_id uuid not null references app_user(id) on delete cascade,
    session_hash bytea not null,
    nonce_hash bytea not null,
    browser_binding_hash bytea not null,
    verifier_ciphertext bytea not null,
    expires_at timestamptz not null,
    created_at timestamptz not null,
    constraint oidc_identity_link_attempt_state_hash_check check (octet_length(state_hash) = 32),
    constraint oidc_identity_link_attempt_session_hash_check check (octet_length(session_hash) = 32),
    constraint oidc_identity_link_attempt_nonce_hash_check check (octet_length(nonce_hash) = 32),
    constraint oidc_identity_link_attempt_browser_binding_hash_check check (octet_length(browser_binding_hash) = 32),
    constraint oidc_identity_link_attempt_verifier_check check (octet_length(verifier_ciphertext) > 0)
);
create index oidc_identity_link_attempt_expires_at_state_hash_idx
    on oidc_identity_link_attempt (expires_at, state_hash);
-- +goose StatementEnd

-- +goose Down
drop table oidc_identity_link_attempt;
