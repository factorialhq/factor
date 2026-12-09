{{generated_header}}
/*
Fractional-index ordering functions for {{table}}:
{{function_list}}

Manual schema requirements (never generated):
    {{order_key_requirement}}
    create index on {{table}} (order_key, id);
{{scope_requirements}}    backfill order_key from fractional_keys_between('', '', row count)

Order is global across the table: order_key collate "C", then id. id breaks ties
between equal keys left by concurrent reorders. Neighbors always come from the
whole table. {{scope_description}}

These functions only order rows. Callers own every domain rule, including
whether the moving rows may sit next to the anchor.
 */

/*
{{insert_before}}(ids, before_id) moves ids directly before before_id. Moving rows
keep their current relative order, whatever order the array is in.

Returns needs_rebalance when the key space is too narrow. If updated_count is 0,
nothing moved; otherwise the rows moved but their keys are long. Either way the
caller repairs a window around the anchor.
 */
create or replace function {{insert_before}}(ids uuid[], before_id uuid)
    returns table (
        updated_count integer,
        needs_rebalance boolean
    )
    language plpgsql
    volatile
    as $function$
declare
    moving_count integer := coalesce(cardinality(ids), 0);
    row_count integer;
    lower_key text;
    upper_key text;
    anchor_is_scope_first boolean;
    new_keys text[];
    keys_need_rebalance boolean;
begin
    perform _fractional_index_validate_move(ids, before_id);
    if moving_count = 0 then
        return query select 0, false;
        return;
    end if;

{{advisory_lock}}    /*
    LOCK THE ANCHOR AND MOVING ROWS BEFORE READING KEYS.
    A repair window locks the rows it rewrites and the row just outside each
    end. Locking before_id here queues this reorder behind an active repair of
    the same region, so it never writes keys into a window that is being
    rewritten. Neighbors stay unlocked, so
    unrelated reorders never wait on each other. Rows are locked in id order,
    the same order repair windows use, so this and a repair can't deadlock.
    Transactions calling several of these functions lock in batches and still
    can; Postgres aborts one.
     */
    select count(*) into row_count
    from (
        select t.id
        from {{table}} t
        where t.id = any (ids || before_id)
        order by t.id
        for no key update
    ) locked;
    if row_count <> moving_count + 1 then
        if not exists (select 1 from {{table}} t where t.id = before_id) then
            raise exception using errcode = 'no_data_found', message = '{{table}} anchor row does not exist';
        end if;
        raise exception using errcode = 'no_data_found', message = '{{table}} rows to move do not all exist';
    end if;

    with anchor as (
        select t.id, t.order_key, {{scope_expr}} as scope
        from {{table}} t
        where t.id = before_id
    ),
    -- nearest row before the anchor in the whole table, ignoring moving rows
    previous_global as (
        select t.order_key
        from {{table}} t, anchor a
        where {{keyed}}(t.order_key, t.id) < (a.order_key, a.id)
            and t.id <> all (ids)
        order by t.order_key desc, t.id desc
        limit 1
    ),
    -- any row before the anchor in the anchor's scope, ignoring moving rows
    previous_in_scope as (
        select t.id
        from {{table}} t, anchor a
        where {{scope_expr}} = a.scope
            and {{keyed}}(t.order_key, t.id) < (a.order_key, a.id)
            and t.id <> all (ids)
        limit 1
    )
    select p.order_key, a.order_key, not exists (select 1 from previous_in_scope)
    into lower_key, upper_key, anchor_is_scope_first
    from anchor a
    left join previous_global p on true;

    if lower_key collate "C" >= upper_key collate "C" then
        -- concurrent reorders left equal keys around the anchor; only a repair makes room
        return query select 0, true;
        return;
    end if;

    if lower_key is not null and anchor_is_scope_first then
        -- The anchor is the first row of its scope and the previous row belongs to
        -- another scope. Keep new keys next to the anchor so the gap after that
        -- other scope stays open.
        select k.keys, k.needs_rebalance into new_keys, keys_need_rebalance
        from fractional_keys_near(lower_key, upper_key, moving_count, true) k;
    else
        select k.keys, k.needs_rebalance into new_keys, keys_need_rebalance
        from fractional_keys_between(coalesce(lower_key, ''), upper_key, moving_count) k;
    end if;
    if new_keys is null then
        return query select 0, true;
        return;
    end if;

    with moving as (
        select t.id, row_number() over (order by t.order_key, t.id) as position
        from {{table}} t
        where t.id = any (ids)
    )
    update {{table}} t
    set order_key = k.new_key
    from moving m
    join unnest(new_keys) with ordinality as k(new_key, position) on k.position = m.position
    where t.id = m.id;
    get diagnostics row_count = row_count;
    return query select row_count, keys_need_rebalance;
end;
$function$;

/*
{{insert_after}}(ids, after_id) moves ids directly after after_id. Moving rows
keep their current relative order, whatever order the array is in.

Returns needs_rebalance when the key space is too narrow. If updated_count is 0,
nothing moved; otherwise the rows moved but their keys are long. Either way the
caller repairs a window around the anchor.
 */
create or replace function {{insert_after}}(ids uuid[], after_id uuid)
    returns table (
        updated_count integer,
        needs_rebalance boolean
    )
    language plpgsql
    volatile
    as $function$
declare
    moving_count integer := coalesce(cardinality(ids), 0);
    row_count integer;
    lower_key text;
    upper_key text;
    anchor_is_scope_last boolean;
    new_keys text[];
    keys_need_rebalance boolean;
begin
    perform _fractional_index_validate_move(ids, after_id);
    if moving_count = 0 then
        return query select 0, false;
        return;
    end if;

{{advisory_lock}}    /*
    LOCK THE ANCHOR AND MOVING ROWS BEFORE READING KEYS.
    A repair window locks the rows it rewrites and the row just outside each
    end. Locking after_id here queues this reorder behind an active repair of
    the same region, so it never writes keys into a window that is being
    rewritten. Neighbors stay unlocked, so
    unrelated reorders never wait on each other. Rows are locked in id order,
    the same order repair windows use, so this and a repair can't deadlock.
    Transactions calling several of these functions lock in batches and still
    can; Postgres aborts one.
     */
    select count(*) into row_count
    from (
        select t.id
        from {{table}} t
        where t.id = any (ids || after_id)
        order by t.id
        for no key update
    ) locked;
    if row_count <> moving_count + 1 then
        if not exists (select 1 from {{table}} t where t.id = after_id) then
            raise exception using errcode = 'no_data_found', message = '{{table}} anchor row does not exist';
        end if;
        raise exception using errcode = 'no_data_found', message = '{{table}} rows to move do not all exist';
    end if;

    with anchor as (
        select t.id, t.order_key, {{scope_expr}} as scope
        from {{table}} t
        where t.id = after_id
    ),
    -- nearest row after the anchor in the whole table, ignoring moving rows
    next_global as (
        select t.order_key
        from {{table}} t, anchor a
        where {{keyed}}(t.order_key, t.id) > (a.order_key, a.id)
            and t.id <> all (ids)
        order by t.order_key, t.id
        limit 1
    ),
    -- any row after the anchor in the anchor's scope, ignoring moving rows
    next_in_scope as (
        select t.id
        from {{table}} t, anchor a
        where {{scope_expr}} = a.scope
            and {{keyed}}(t.order_key, t.id) > (a.order_key, a.id)
            and t.id <> all (ids)
        limit 1
    )
    select a.order_key, n.order_key, not exists (select 1 from next_in_scope)
    into lower_key, upper_key, anchor_is_scope_last
    from anchor a
    left join next_global n on true;

    if lower_key collate "C" >= upper_key collate "C" then
        -- concurrent reorders left equal keys around the anchor; only a repair makes room
        return query select 0, true;
        return;
    end if;

    if upper_key is not null and anchor_is_scope_last then
        -- The anchor is the last row of its scope and the next row belongs to
        -- another scope. Keep new keys next to the anchor so the gap before that
        -- other scope stays open.
        select k.keys, k.needs_rebalance into new_keys, keys_need_rebalance
        from fractional_keys_near(lower_key, upper_key, moving_count, false) k;
    else
        select k.keys, k.needs_rebalance into new_keys, keys_need_rebalance
        from fractional_keys_between(lower_key, coalesce(upper_key, ''), moving_count) k;
    end if;
    if new_keys is null then
        return query select 0, true;
        return;
    end if;

    with moving as (
        select t.id, row_number() over (order by t.order_key, t.id) as position
        from {{table}} t
        where t.id = any (ids)
    )
    update {{table}} t
    set order_key = k.new_key
    from moving m
    join unnest(new_keys) with ordinality as k(new_key, position) on k.position = m.position
    where t.id = m.id;
    get diagnostics row_count = row_count;
    return query select row_count, keys_need_rebalance;
end;
$function$;

/*
{{repair_window}}(anchor_id, num_before, num_after) rewrites a small window with
compact keys: num_before rows before anchor_id, the anchor, and num_after rows
after it, in global order across scopes. Rows keep their order; only their keys
change.

Returns needs_rebalance when the window cannot be repaired: no room between the
rows just outside it, keys that still reach the length limit, or rows that moved
while the window was being locked. It never widens the window or retries; the
caller logs it and a larger repair runs later.
 */
create or replace function {{repair_window}}(anchor_id uuid, num_before integer, num_after integer)
    returns table (
        updated_count integer,
        needs_rebalance boolean
    )
    language plpgsql
    volatile
    as $function$
declare
    window_ids uuid[];
    lower_id uuid;
    upper_id uuid;
    current_lower_id uuid;
    current_upper_id uuid;
    lower_key text;
    upper_key text;
    window_count integer;
    rows_inside integer;
    row_count integer;
    new_keys text[];
    keys_need_rebalance boolean;
begin
    if anchor_id is null then
        raise exception using errcode = 'invalid_parameter_value', message = 'anchor id must not be null';
    end if;
    if num_before is null or num_before < 0 or num_after is null or num_after < 0 then
        raise exception using errcode = 'invalid_parameter_value', message = 'repair window sizes must be zero or more';
    end if;
    if not exists (select 1 from {{table}} t where t.id = anchor_id) then
        raise exception using errcode = 'no_data_found', message = '{{table}} anchor row does not exist';
    end if;

    -- Pick the window and the row just outside each end. This read is not
    -- locked; it is checked again once the rows are locked.
    with anchor as (
        select t.id, t.order_key
        from {{table}} t
        where t.id = anchor_id
    ),
    before_rows as (
        select nearest.id, row_number() over (order by nearest.order_key desc, nearest.id desc) as distance
        from (
            select t.id, t.order_key
            from {{table}} t, anchor a
            where {{keyed}}(t.order_key, t.id) < (a.order_key, a.id)
            order by t.order_key desc, t.id desc
            limit num_before + 1
        ) nearest
    ),
    after_rows as (
        select nearest.id, row_number() over (order by nearest.order_key, nearest.id) as distance
        from (
            select t.id, t.order_key
            from {{table}} t, anchor a
            where {{keyed}}(t.order_key, t.id) > (a.order_key, a.id)
            order by t.order_key, t.id
            limit num_after + 1
        ) nearest
    )
    select
        array(
            select a.id from anchor a
            union all
            select b.id from before_rows b where b.distance <= num_before
            union all
            select r.id from after_rows r where r.distance <= num_after
        ),
        (select b.id from before_rows b where b.distance = num_before + 1),
        (select r.id from after_rows r where r.distance = num_after + 1)
    into window_ids, lower_id, upper_id;

{{advisory_lock}}    /*
    LOCK THE WINDOW AND THE ROW JUST OUTSIDE EACH END.
    Insert functions lock their anchor first, so a reorder anchored on any of
    these rows waits for this repair and then reads the rewritten keys. The
    outer rows keep their keys; they are locked because a reorder anchored on
    one of them would otherwise place rows against the window's old edge key.
    Rows are locked in id order, the same order the insert functions use, so
    this and an insert can't deadlock. Transactions calling several of these
    functions lock in batches and still can; Postgres aborts one.
     */
    perform 1
    from (
        select t.id
        from {{table}} t
        where t.id = any (window_ids || lower_id || upper_id)
        order by t.id
        for no key update
    ) locked;

    -- Re-read after locking. A reorder that committed before the lock was
    -- granted may have moved rows into, out of, or next to the window; then this
    -- is no longer the window that was picked.
    with window_rows as (
        select t.id, t.order_key
        from {{table}} t
        where t.id = any (window_ids)
    ),
    first_row as (
        select w.id, w.order_key
        from window_rows w
        order by w.order_key, w.id
        limit 1
    ),
    last_row as (
        select w.id, w.order_key
        from window_rows w
        order by w.order_key desc, w.id desc
        limit 1
    ),
    previous_row as (
        select t.id, t.order_key
        from {{table}} t, first_row f
        where {{keyed}}(t.order_key, t.id) < (f.order_key, f.id)
        order by t.order_key desc, t.id desc
        limit 1
    ),
    next_row as (
        select t.id, t.order_key
        from {{table}} t, last_row l
        where {{keyed}}(t.order_key, t.id) > (l.order_key, l.id)
        order by t.order_key, t.id
        limit 1
    ),
    moved_inside as (
        select count(*) as moved_count
        from {{table}} t, first_row f, last_row l
        where {{keyed}}(t.order_key, t.id) > (f.order_key, f.id)
            and (t.order_key, t.id) < (l.order_key, l.id)
            and t.id <> all (window_ids)
    )
    select
        (select count(*) from window_rows),
        (select p.id from previous_row p),
        (select p.order_key from previous_row p),
        (select n.id from next_row n),
        (select n.order_key from next_row n),
        (select m.moved_count from moved_inside m)
    into window_count, current_lower_id, lower_key, current_upper_id, upper_key, rows_inside;

    if window_count <> cardinality(window_ids)
        or current_lower_id is distinct from lower_id
        or current_upper_id is distinct from upper_id
        or rows_inside > 0 then
        return query select 0, true;
        return;
    end if;
    if lower_key collate "C" >= upper_key collate "C" then
        -- the rows around the window share a key; only a larger repair makes room
        return query select 0, true;
        return;
    end if;

    select k.keys, k.needs_rebalance into new_keys, keys_need_rebalance
    from fractional_keys_between(coalesce(lower_key, ''), coalesce(upper_key, ''), window_count) k;
    if new_keys is null then
        return query select 0, true;
        return;
    end if;

    with window_rows as (
        select t.id, row_number() over (order by t.order_key, t.id) as position
        from {{table}} t
        where t.id = any (window_ids)
    )
    update {{table}} t
    set order_key = k.new_key
    from window_rows w
    join unnest(new_keys) with ordinality as k(new_key, position) on k.position = w.position
    where t.id = w.id;
    get diagnostics row_count = row_count;
    return query select row_count, keys_need_rebalance;
end;
$function$;

/*
{{scope_end_keys}}(scopes) returns one key per entry in scopes: keys[i] belongs at the end of scope
scopes[i]. It reads rows but writes none, so a new row costs one insert instead of an insert plus a
move, and callers write the key themselves.

Keys for a scope hug that scope's last row, leaving the gap toward the next scope open. A scope with
no rows yet, or whose last row ends the table, gets keys after every row; table-end keys never repeat
within one call.

repair_anchor_ids lists the last row of each scope whose key space was too tight. Callers write
their rows first and then repair those windows. When the keys still fit at the scope's edge, the new
rows sit inside the repaired window. When a scope edge has no room at all the keys fall back to the
end of the table: the rows are still last within their scope, but they stay at the table's end for
good, because a repair never changes order. The repair only compacts the tight edge so later rows fit.
 */
create or replace function {{scope_end_keys}}(scopes {{scope_type}}[])
    returns table (
        keys text[],
        needs_rebalance boolean,
        repair_anchor_ids uuid[]
    )
    language plpgsql
    volatile
    as $function$
declare
    scope_group record;
    generated record;
    anchor_id uuid;
    lower_key text;
    upper_key text;
    table_max_key text;
    used_table_end boolean;
    scope_position bigint;
    key_index integer;
    scope_keys text[];
    tight_anchor_ids uuid[] := '{}';
begin
    if scopes is null then
        raise exception using errcode = 'invalid_parameter_value', message = 'scopes must not be null';
    end if;
    if array_position(scopes, null) is not null then
        raise exception using errcode = 'invalid_parameter_value', message = 'scopes must not contain null';
    end if;
    if cardinality(scopes) = 0 then
        return query select '{}'::text[], false, '{}'::uuid[];
        return;
    end if;

    keys := array_fill(null::text, array[cardinality(scopes)]);
    select max(t.order_key) into table_max_key from {{table}} t;

    for scope_group in
        select s.scope, array_agg(s.position order by s.position) as positions
        from unnest(scopes) with ordinality as s(scope, position)
        group by s.scope
        order by s.scope
    loop
        anchor_id := null;
        lower_key := null;
        upper_key := null;
        used_table_end := false;

        -- the scope's last row, and the row after it in the whole table
        select t.id, t.order_key into anchor_id, lower_key
        from {{table}} t
        where {{scope_expr}} = scope_group.scope
        order by t.order_key desc, t.id desc
        limit 1;
        if anchor_id is not null then
            select t.order_key into upper_key
            from {{table}} t
            where (t.order_key, t.id) > (lower_key collate "C", anchor_id)
            order by t.order_key, t.id
            limit 1;
            if upper_key is null then
                -- scope ends the table: go after any table-end keys already handed out
                lower_key := table_max_key;
                used_table_end := true;
            end if;
        else
            -- nothing in this scope yet, so its rows go after every row in the table
            lower_key := table_max_key;
            used_table_end := true;
        end if;

        generated := null;
        if upper_key is null or lower_key collate "C" < upper_key collate "C" then
            select k.keys, k.needs_rebalance into generated
            from fractional_keys_near(coalesce(lower_key, ''), coalesce(upper_key, ''), cardinality(scope_group.positions), false) k;
        end if;

        if generated is null or generated.keys is null then
            -- no room at this scope's edge: fall back to the end of the table and ask for a repair
            select k.keys into scope_keys
            from fractional_keys_between(coalesce(table_max_key, ''), '', cardinality(scope_group.positions)) k;
            used_table_end := true;
            if anchor_id is not null then
                tight_anchor_ids := tight_anchor_ids || anchor_id;
            end if;
        else
            scope_keys := generated.keys;
            if generated.needs_rebalance and anchor_id is not null then
                tight_anchor_ids := tight_anchor_ids || anchor_id;
            end if;
        end if;

        if used_table_end then
            -- these keys came from the end of the table, so the next scope that lands there
            -- continues after them instead of being handed the same keys
            table_max_key := scope_keys[cardinality(scope_keys)];
        end if;

        key_index := 0;
        foreach scope_position in array scope_group.positions loop
            key_index := key_index + 1;
            keys[scope_position] := scope_keys[key_index];
        end loop;
    end loop;

    return query select keys, cardinality(tight_anchor_ids) > 0, tight_anchor_ids;
end;
$function$;
