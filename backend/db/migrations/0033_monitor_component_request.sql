-- 0033_monitor_component_request.sql
--
-- A monitor component can ask its URL with more than a plain GET. The method,
-- custom headers, basic or bearer auth, optional body and its own interval sit
-- beside the URL. The header values and auth credentials are sealed with the
-- app key, the way alert channel secrets are, so a database read never shows
-- them in the clear.

alter table component_checks
	add column if not exists method text not null default 'GET'
		check (method in ('GET', 'POST', 'HEAD')),
	add column if not exists request_headers text,
	add column if not exists auth_type text not null default 'none'
		check (auth_type in ('none', 'basic', 'bearer')),
	add column if not exists auth_config text,
	add column if not exists body text,
	add column if not exists body_type text,
	add column if not exists interval_seconds integer
		check (interval_seconds is null or interval_seconds >= 60),
	add column if not exists next_check_at timestamptz,
	add column if not exists last_checked_at timestamptz;

create index if not exists component_checks_next_check_idx
	on component_checks (next_check_at) where next_check_at is not null;
