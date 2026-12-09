{{generated_header}}
/*
Fractional indexing assigns sortable text keys so rows can be inserted or moved
without renumbering the rows around them.

Key format: zero or more leading dashes followed by lowercase letters
(^-*[a-z]+$), compared with COLLATE "C". Because '-' sorts before every letter,
keys with more dashes sort before keys with fewer dashes. A dash count is a
"class". Inside one class the letters are base-26 fraction digits (a = 0 ...
z = 25), so "bm" is 1/26 + 12/26^2.

The functions below work on integer values: a key's letters scaled by 26^width.
At one width, comparing values compares keys.

Generated keys never end in 'a'. Nothing sorts between a key and the same key
followed by 'a' ('b' < 'ba' has no key between), so such keys create dead gaps.

needs_rebalance is true when no key fits or any generated key reaches
{{rebalance_length}} characters. That is an expected result, not an error; callers
repair a window of rows. Invalid input is an error (SQLSTATE 22023).
 */

-- Functions starting with _ are internal helpers. Callers use fractional_keys_between and fractional_keys_near.

-- floor(letters as a fraction * 26^width). Null letters are the fraction 0.
create or replace function _fractional_key_value(letters text, width integer)
    returns numeric
    language plpgsql
    immutable
    parallel safe
    as $function$
declare
    result numeric := 0;
begin
    for digit_position in 1..width loop
        result := result * 26;
        if letters is not null and digit_position <= length(letters) then
            result := result + ascii(substr(letters, digit_position, 1)) - ascii('a');
        end if;
    end loop;
    return result;
end;
$function$;

-- Renders a value at width as a key in dash class dash_count, without trailing 'a' digits.
create or replace function _fractional_key_from_value(dash_count integer, key_value numeric, width integer)
    returns text
    language plpgsql
    immutable
    parallel safe
    as $function$
declare
    letters text := '';
    remaining numeric := key_value;
begin
    for digit_position in 1..width loop
        letters := chr(ascii('a') + mod(remaining, 26)::integer) || letters;
        remaining := div(remaining, 26);
    end loop;
    return repeat('-', dash_count) || rtrim(letters, 'a');
end;
$function$;

create or replace function _fractional_keys_validate(lower_key text, upper_key text, num integer)
    returns void
    language plpgsql
    immutable
    parallel safe
    as $function$
begin
    if num is null or num < 0 then
        raise exception using errcode = 'invalid_parameter_value', message = 'fractional indexing key count must be zero or more';
    end if;
    if nullif(lower_key, '') !~ '^-*[a-z]+$' or nullif(upper_key, '') !~ '^-*[a-z]+$' then
        raise exception using errcode = 'invalid_parameter_value', message = 'fractional indexing keys must contain lowercase letters a-z with optional leading dashes';
    end if;
    if nullif(lower_key, '') collate "C" >= nullif(upper_key, '') collate "C" then
        raise exception using errcode = 'invalid_parameter_value', message = 'fractional indexing lower key must be less than upper key';
    end if;
end;
$function$;

-- Chooses between two valid key lists (for example 'azz' or '-z' before 'b').
-- Returns preferred unless it is null or its longest key is more than slack characters longer than alternative's.
create or replace function _fractional_keys_pick_shorter(preferred text[], alternative text[], slack integer)
    returns text[]
    language sql
    immutable
    parallel safe
    as $function$
    select case
        when preferred is null then alternative
        when alternative is null then preferred
        when (select max(length(k)) from unnest(preferred) k) > (select max(length(k)) from unnest(alternative) k) + slack then alternative
        else preferred
    end
$function$;

/*
Spreads num keys evenly strictly between two fractions of one dash class, at the
smallest width with room. Null lower_letters is the fraction 0 and null
upper_letters is the fraction 1. Returns null when the fractions are equal (no
key can ever fit).
 */
create or replace function _fractional_keys_span(dash_count integer, lower_letters text, upper_letters text, num integer)
    returns text[]
    language plpgsql
    immutable
    parallel safe
    as $function$
declare
    upper_width integer := coalesce(length(rtrim(upper_letters, 'a')), 0);
    -- once both bounds are exact, each extra digit multiplies the gap by 26
    max_width integer := greatest(coalesce(length(lower_letters), 0), coalesce(length(upper_letters), 0)) + length((num + 1)::text) + 1;
    width integer := 0;
    lower_value numeric;
    upper_value numeric;
    gap numeric;
    result text[] := '{}';
begin
    loop
        width := width + 1;
        if width > max_width then
            return null;
        end if;
        -- floor of the lower bound: every candidate above it is above the real bound
        lower_value := _fractional_key_value(lower_letters, width);
        if upper_letters is null then
            upper_value := trunc(26::numeric ^ width);
        elsif width < upper_width then
            -- truncated upper bound rounds up: every candidate below it stays below the real bound
            upper_value := _fractional_key_value(upper_letters, width) + 1;
        else
            upper_value := _fractional_key_value(upper_letters, width);
        end if;
        gap := upper_value - lower_value;
        exit when gap >= num + 1;
    end loop;
    for item_number in 1..num loop
        result := result || _fractional_key_from_value(dash_count, lower_value + div(item_number * gap, num + 1), width);
    end loop;
    return result;
end;
$function$;

/*
Places num keys one step apart directly next to one bound of a dash class
(upper when hug_upper, else lower), staying inside the half of the gap nearest
that bound. Null bounds are the fractions 0 and 1.

It steps at the hugged bound's own width and skips values whose last digit is
0: those render with a trailing 'a', and the shorter key would make the next
insert step at a coarser width. When the width is full it jumps by
max(2, half the width) digits, so repeated inserts at one edge grow keys roughly
logarithmically instead of one character per ~25 inserts.
 */
create or replace function _fractional_keys_hug(dash_count integer, lower_letters text, upper_letters text, num integer, hug_upper boolean)
    returns text[]
    language plpgsql
    immutable
    parallel safe
    as $function$
declare
    anchor_width integer := greatest(coalesce(length(rtrim(case when hug_upper then upper_letters else lower_letters end, 'a')), 0), 1);
    lower_width integer := coalesce(length(rtrim(lower_letters, 'a')), 0);
    first_jump integer := greatest(2, (anchor_width + 1) / 2);
    max_width integer := greatest(coalesce(length(lower_letters), 0), coalesce(length(upper_letters), 0), anchor_width) + first_jump + 2 * length((num + 1)::text) + 3;
    step integer := case when hug_upper then -1 else 1 end;
    width integer := anchor_width;
    lower_value numeric;
    upper_value numeric;
    candidate numeric;
    result text[] := '{}';
begin
    loop
        if width > max_width then
            return null;
        end if;
        if hug_upper then
            -- upper is exact at this width; a truncated lower bound rounds up
            if upper_letters is null then
                upper_value := trunc(26::numeric ^ width);
            else
                upper_value := _fractional_key_value(upper_letters, width);
            end if;
            lower_value := _fractional_key_value(lower_letters, width) + case when width < lower_width then 1 else 0 end;
        else
            -- lower is exact at this width; a truncated upper bound rounds down
            lower_value := _fractional_key_value(lower_letters, width);
            if upper_letters is null then
                upper_value := trunc(26::numeric ^ width);
            else
                upper_value := _fractional_key_value(upper_letters, width);
            end if;
        end if;
        -- walk num steps away from the hugged bound to find the farthest key
        candidate := case when hug_upper then upper_value else lower_value end;
        for item_number in 1..num loop
            candidate := candidate + step;
            if mod(candidate, 26) = 0 then
                candidate := candidate + step;
            end if;
        end loop;
        exit when hug_upper and candidate >= 1 and 2 * candidate >= lower_value + upper_value;
        exit when not hug_upper and 2 * candidate <= lower_value + upper_value;
        width := width + case when width = anchor_width then first_jump else 1 end;
    end loop;
    -- render in ascending order, starting from the lowest key
    if not hug_upper then
        candidate := lower_value + 1;
        if mod(candidate, 26) = 0 then
            candidate := candidate + 1;
        end if;
    end if;
    for item_number in 1..num loop
        result := result || _fractional_key_from_value(dash_count, candidate, width);
        candidate := candidate + 1;
        if mod(candidate, 26) = 0 then
            candidate := candidate + 1;
        end if;
    end loop;
    return result;
end;
$function$;

/*
fractional_keys_between(lower_key, upper_key, num) returns num strictly
increasing keys greater than lower_key and less than upper_key. An empty bound
is unbounded.

- Both bounds empty: compact keys spread evenly with room at both ends.
- One bound empty: keys step away from the only bound, leaving the open side free.
- Both bounds: keys spread evenly across the gap at the smallest width.

keys is null (with needs_rebalance) when no key fits between the bounds.
 */
create or replace function fractional_keys_between(lower_key text, upper_key text, num integer, out keys text[], out needs_rebalance boolean)
    language plpgsql
    immutable
    parallel safe
    as $function$
declare
    lower_bound text := nullif(lower_key, '');
    upper_bound text := nullif(upper_key, '');
    lower_letters text := ltrim(lower_bound, '-');
    upper_letters text := ltrim(upper_bound, '-');
    lower_dashes integer := length(lower_bound) - length(ltrim(lower_bound, '-'));
    upper_dashes integer := length(upper_bound) - length(ltrim(upper_bound, '-'));
begin
    perform _fractional_keys_validate(lower_key, upper_key, num);
    if num = 0 then
        keys := '{}';
        needs_rebalance := false;
        return;
    end if;
    if lower_bound is null and upper_bound is null then
        keys := _fractional_keys_span(0, null, null, num);
    elsif lower_bound is null then
        -- Two options: keep upper_key's dash count (before 'b' -> 'azz') or add a
        -- dash (before 'b' -> '-z'). Keep the dash count unless adding a dash is at
        -- least two characters shorter: a new dash only has 25 one-letter keys, so
        -- switching eagerly would add a dash on almost every prepend.
        keys := _fractional_keys_pick_shorter(
            _fractional_keys_hug(upper_dashes, null, upper_letters, num, true),
            _fractional_keys_hug(upper_dashes + 1, null, null, num, true),
            1);
    elsif upper_bound is null then
        keys := _fractional_keys_hug(lower_dashes, lower_letters, null, num, false);
        if lower_dashes > 0 then
            -- nothing sorts after lower_key, so the class with one less dash is empty
            keys := _fractional_keys_pick_shorter(keys, _fractional_keys_hug(lower_dashes - 1, null, null, num, false), 1);
        end if;
    elsif lower_dashes = upper_dashes then
        keys := _fractional_keys_span(lower_dashes, lower_letters, upper_letters, num);
    else
        -- lower_key has more dashes: the gap is the top of its class, any class
        -- strictly between, and the bottom of upper_key's class
        keys := _fractional_keys_pick_shorter(
            _fractional_keys_span(upper_dashes, null, upper_letters, num),
            _fractional_keys_span(lower_dashes, lower_letters, null, num),
            0);
        if lower_dashes - upper_dashes > 1 then
            keys := _fractional_keys_pick_shorter(_fractional_keys_span(upper_dashes + 1, null, null, num), keys, 0);
        end if;
    end if;
    needs_rebalance := keys is null or exists (
        select 1 from unnest(keys) as generated(generated_key) where length(generated_key) >= {{rebalance_length}}
    );
end;
$function$;

/*
fractional_keys_near(lower_key, upper_key, num, near_upper) is
fractional_keys_between with keys placed directly next to one bound (upper_key
when near_upper, else lower_key), preserving the space toward the other bound.

Ordering functions use it at scope edges: inserting after the last row of a
scope keeps new keys next to that row, so the gap before the next scope's first
row stays open.

With an empty bound this is fractional_keys_between, which already steps away
from the only bound. When no key fits next to the bound it falls back to
spreading across the whole gap.
 */
create or replace function fractional_keys_near(lower_key text, upper_key text, num integer, near_upper boolean, out keys text[], out needs_rebalance boolean)
    language plpgsql
    immutable
    parallel safe
    as $function$
declare
    lower_letters text := ltrim(lower_key, '-');
    upper_letters text := ltrim(upper_key, '-');
    lower_dashes integer := length(lower_key) - length(ltrim(lower_key, '-'));
    upper_dashes integer := length(upper_key) - length(ltrim(upper_key, '-'));
begin
    if nullif(lower_key, '') is null or nullif(upper_key, '') is null or num = 0 then
        select b.keys, b.needs_rebalance into keys, needs_rebalance
        from fractional_keys_between(lower_key, upper_key, num) b;
        return;
    end if;
    perform _fractional_keys_validate(lower_key, upper_key, num);
    if near_upper is null then
        raise exception using errcode = 'invalid_parameter_value', message = 'fractional indexing near_upper must not be null';
    end if;
    if lower_dashes = upper_dashes then
        keys := _fractional_keys_hug(lower_dashes, lower_letters, upper_letters, num, near_upper);
    elsif near_upper then
        -- upper_key has fewer dashes: step down inside its class
        keys := _fractional_keys_hug(upper_dashes, null, upper_letters, num, true);
    else
        -- lower_key has more dashes: step up inside its class
        keys := _fractional_keys_hug(lower_dashes, lower_letters, null, num, false);
    end if;
    if keys is null then
        select b.keys into keys
        from fractional_keys_between(lower_key, upper_key, num) b;
    end if;
    needs_rebalance := keys is null or exists (
        select 1 from unnest(keys) as generated(generated_key) where length(generated_key) >= {{rebalance_length}}
    );
end;
$function$;

-- Shared argument checks for generated ordering functions.
create or replace function _fractional_index_validate_ids(ids uuid[])
    returns void
    language plpgsql
    immutable
    parallel safe
    as $function$
begin
    if ids is null then
        raise exception using errcode = 'invalid_parameter_value', message = 'ids to move must not be null';
    end if;
    if array_position(ids, null) is not null then
        raise exception using errcode = 'invalid_parameter_value', message = 'ids to move must not contain null';
    end if;
    if cardinality(ids) <> (select count(distinct moving_id) from unnest(ids) as moving(moving_id)) then
        raise exception using errcode = 'invalid_parameter_value', message = 'ids to move must not contain duplicates';
    end if;
end;
$function$;

create or replace function _fractional_index_validate_move(ids uuid[], anchor_id uuid)
    returns void
    language plpgsql
    immutable
    parallel safe
    as $function$
begin
    perform _fractional_index_validate_ids(ids);
    if anchor_id is null then
        raise exception using errcode = 'invalid_parameter_value', message = 'anchor id must not be null';
    end if;
    if anchor_id = any (ids) then
        raise exception using errcode = 'invalid_parameter_value', message = 'anchor id must not be one of the ids to move';
    end if;
end;
$function$;
