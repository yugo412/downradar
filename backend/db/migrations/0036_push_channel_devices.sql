-- 0036_push_channel_devices.sql
--
-- A guest alert has no account, so its push devices cannot hang off users.
-- Push subscriptions now belong either to an account (shared by its alerts) or
-- to a specific guest alert's push channel. The channel token is what a guest
-- uses to manage its devices without an account.

alter table push_subscriptions alter column user_id drop not null;
alter table push_subscriptions add column channel_id bigint references alert_channels (id) on delete cascade;
alter table push_subscriptions drop constraint if exists push_subscriptions_endpoint_key;
alter table push_subscriptions
    add constraint push_subscriptions_owner_check
    check ((user_id is not null) <> (channel_id is not null));

create unique index push_subscriptions_account_endpoint_uniq
    on push_subscriptions (endpoint) where user_id is not null;
create unique index push_subscriptions_channel_endpoint_uniq
    on push_subscriptions (channel_id, endpoint) where channel_id is not null;
create index push_subscriptions_channel_idx
    on push_subscriptions (channel_id) where channel_id is not null;
