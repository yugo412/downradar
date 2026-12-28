-- 0034_service_region.sql
--
-- A service's region used to live inside its name, such as "AWS Bahrain
-- (me-south-1)". It is display and search metadata rather than something the
-- adapter reads, so it gets a column of its own and the name keeps the place.
-- The region can hold a code, a city, a country or a continent, and it is
-- separate from the endpoint that tells the profile which page to fetch.
--
-- The obvious cases are split here. Every bracketed tail in the catalogue at
-- the time this was written is a region, either a provider's code or the place
-- it names, so the suffix moves to the region column and the name keeps the
-- place. A bracketed label that names no region, such as "Unofficial", stays
-- with the name. A name that would be left with fewer than two characters (or a
-- region longer than the form accepts) is left alone too.

alter table services add column if not exists region text;

with split as (
	select id,
	       btrim(regexp_replace(name, '\s*\([^()]+\)\s*$', '')) as base_name,
	       btrim((regexp_match(name, '\(([^()]+)\)\s*$'))[1]) as region_name
	from services
	where region is null
	  and name ~ '\([^()]+\)\s*$'
)
update services s
set name       = split.base_name,
    region     = split.region_name,
    updated_at = now()
from split
where s.id = split.id
  and length(split.base_name) between 2 and 80
  and length(split.region_name) between 1 and 60
  and lower(split.region_name) not in
      ('unofficial', 'beta', 'preview', 'legacy', 'support', 'experimental')
  and split.base_name <> s.name;
