-- +goose Up
alter table oidc_provider
    add column group_mapping jsonb not null default '{"enabled":false,"claimName":"","mappings":[]}'::jsonb,
    add constraint oidc_provider_group_mapping_object_check check (jsonb_typeof(group_mapping) = 'object');

create table oidc_provider_group_mapping_target (
    provider_id uuid not null references oidc_provider(id) on delete cascade,
    user_group_id uuid not null references user_group(id) on delete restrict,
    primary key (provider_id, user_group_id)
);

create table oidc_identity_group_membership (
    provider_id uuid not null,
    subject text not null,
    user_group_id uuid not null,
    primary key (provider_id, subject, user_group_id),
    constraint oidc_identity_group_membership_identity_fk
        foreign key (provider_id, subject) references external_identity(provider_id, subject) on delete cascade,
    constraint oidc_identity_group_membership_target_fk
        foreign key (provider_id, user_group_id) references oidc_provider_group_mapping_target(provider_id, user_group_id) on delete restrict
);

create index oidc_provider_group_mapping_target_group_idx on oidc_provider_group_mapping_target (user_group_id, provider_id);
create index oidc_identity_group_membership_user_group_idx on oidc_identity_group_membership (user_group_id, provider_id, subject);

-- +goose StatementBegin
create function prepare_oidc_provider_group_mapping() returns trigger language plpgsql as $$
begin
    if new.deleted_at is not null then
        new.group_mapping := '{"enabled":false,"claimName":"","mappings":[]}'::jsonb;
    end if;
    return new;
end
$$;

create function sync_oidc_provider_group_mapping() returns trigger language plpgsql as $$
declare
    target_key text;
    target_id uuid;
begin
    if tg_op = 'UPDATE' then
        if new.group_mapping is distinct from old.group_mapping or not new.enabled or new.deleted_at is not null then
            -- Account mutations resolve permissions while holding this account lock.
            -- Keep one stable order when a provider affects multiple accounts.
            perform account.id
            from app_user account
            where exists (
                select 1
                from external_identity identity
                join oidc_identity_group_membership membership using (provider_id, subject)
                where identity.user_id = account.id and membership.provider_id = new.id
            )
            order by account.id
            for update of account;
            delete from oidc_identity_group_membership where provider_id = new.id;
        end if;
        if new.group_mapping is not distinct from old.group_mapping then
            return new;
        end if;
    end if;

    delete from oidc_provider_group_mapping_target where provider_id = new.id;
    for target_key in
        select distinct item->>'groupKey'
        from jsonb_array_elements(new.group_mapping->'mappings') item
        order by 1
    loop
        if target_key is null
            or target_key !~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
            or target_key = '00000000-0000-0000-0000-000000000000' then
            raise exception 'invalid OIDC group mapping target'
                using errcode = '23514', constraint = 'oidc_provider_group_mapping_target_check';
        end if;
        select id into target_id from user_group
        where key = target_key and not builtin
            and jsonb_typeof(permissions) = 'array'
            and not permissions ?| array['domain:manage','system:manage','admin:access',
                'statistics:read_all','statistics:export_visits','audit:read','audit:export',
                'short_link:read_all','short_link:update_all','short_link:delete_all']
        for share;
        if not found then
            raise exception 'invalid OIDC group mapping target'
                using errcode = '23514', constraint = 'oidc_provider_group_mapping_target_check';
        end if;
        insert into oidc_provider_group_mapping_target (provider_id, user_group_id) values (new.id, target_id);
    end loop;
    return new;
end
$$;
-- +goose StatementEnd

create trigger oidc_provider_group_mapping_prepare
    before insert or update of group_mapping, deleted_at on oidc_provider
    for each row execute function prepare_oidc_provider_group_mapping();
create trigger oidc_provider_group_mapping_sync
    after insert or update of group_mapping, enabled, deleted_at on oidc_provider
    for each row execute function sync_oidc_provider_group_mapping();

create view app_user_effective_supplemental_group as
    select user_id, user_group_id from app_user_group_membership
    union
    select identity.user_id, membership.user_group_id
    from oidc_identity_group_membership membership
    join external_identity identity using (provider_id, subject)
    join oidc_provider provider on provider.id = membership.provider_id
    where provider.enabled and provider.deleted_at is null
        and provider.group_mapping->'enabled' = 'true'::jsonb;

drop trigger oidc_provider_audit on oidc_provider;
create trigger oidc_provider_audit after insert or update or delete on oidc_provider
    for each row execute function record_business_audit('oidc_provider','key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,deleted_at,group_mapping');

-- +goose Down
lock table oidc_provider in access exclusive mode;
lock table oidc_identity_group_membership in access exclusive mode;
-- +goose StatementBegin
do $$
begin
    if exists (select 1 from oidc_identity_group_membership) then
        raise exception 'cannot rollback OIDC group mapping while derived memberships exist';
    end if;
    if exists (select 1 from oidc_provider where group_mapping <> '{"enabled":false,"claimName":"","mappings":[]}'::jsonb) then
        raise exception 'cannot rollback OIDC group mapping while non-default mapping configuration exists';
    end if;
end
$$;
-- +goose StatementEnd

drop view app_user_effective_supplemental_group;
drop trigger oidc_provider_group_mapping_sync on oidc_provider;
drop trigger oidc_provider_group_mapping_prepare on oidc_provider;
drop function sync_oidc_provider_group_mapping();
drop function prepare_oidc_provider_group_mapping();
drop table oidc_identity_group_membership;
drop table oidc_provider_group_mapping_target;
drop trigger oidc_provider_audit on oidc_provider;
create trigger oidc_provider_audit after insert or update or delete on oidc_provider
    for each row execute function record_business_audit('oidc_provider','key,display_name,issuer_url,client_id,client_secret_ciphertext,authorization_endpoint,token_endpoint,jwks_uri,allowed_email_domains,enabled,deleted_at');
alter table oidc_provider drop constraint oidc_provider_group_mapping_object_check, drop column group_mapping;
