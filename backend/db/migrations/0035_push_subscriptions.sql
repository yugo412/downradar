-- 0035_push_subscriptions.sql
--
-- Web Push devices belong to an account, not to a single alert: one browser
-- subscription can receive every alert the account has chosen to deliver by
-- push. The endpoint and its keys are private to the server and are never
-- handed back by the API. An alert keeps one `push` channel row like the other
-- ways of arriving; the delivery sends to every device the account registered.

create table push_subscriptions (
    id              bigserial   primary key,
    user_id         bigint      not null references users (id) on delete cascade,
    endpoint        text        not null unique,
    p256dh          text        not null,
    auth            text        not null,
    label           text        not null default '',
    user_agent      text        not null default '',
    created_at      timestamptz not null default now(),
    updated_at      timestamptz not null default now(),
    last_used_at    timestamptz,
    last_failure_at timestamptz,
    last_error      text
);

create index push_subscriptions_user_idx on push_subscriptions (user_id);
create index push_subscriptions_seen_idx
    on push_subscriptions (greatest(updated_at, coalesce(last_used_at, updated_at)));
