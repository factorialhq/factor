-- The role the app's connections switch to (app.NewPool): it owns no table and doesn't bypass row level security, so
-- the policies hold it to the transaction's org even when the app connects as the tables' owner or a superuser.
-- migrations.Run creates it before migrating and grants it the schema, as the migrations can't (roles are the server's,
-- not a database's, and pg-schema-diff only diffs grants on tables); this file declares both too, for the scratch
-- databases the schema is diffed in.
--
-- Keep this file last in schema_order.yaml: its grant covers the tables the files before it make.
do $$
begin
    create role scaffold_app nologin;
exception when duplicate_object or unique_violation then null;
end
$$;

grant usage on schema app to scaffold_app;
grant select, insert, update, delete on all tables in schema app to scaffold_app;
revoke all on db_migrations from scaffold_app;
