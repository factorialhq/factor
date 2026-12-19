/*
Statement 0
  - HAS_UNTRACKABLE_DEPENDENCIES: Dependencies, i.e. other functions used in the function body, of non-sql functions cannot be tracked. As a result, we cannot guarantee that function dependencies are ordered properly relative to this statement. For adds, this means you need to ensure that all functions this function depends on are created/altered before this statement.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE OR REPLACE FUNCTION app.users_time_zone_check()
 RETURNS trigger
 LANGUAGE plpgsql
AS $function$
declare
    current_zone text := current_setting('timezone');
begin
    perform set_config('timezone', new.time_zone, true);
    perform set_config('timezone', current_zone, true);
    return null;
exception when invalid_parameter_value then
    raise exception 'user % has unknown time zone %', new.id, new.time_zone
        using errcode = '23514', constraint = 'users_time_zone_check';
end;
$function$
;

/*
Statement 1
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."api_keys" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"expires_at" timestamp with time zone DEFAULT (now() + '3 mons'::interval) NOT NULL,
	"revoked_at" timestamp with time zone,
	"key_hash" bytea NOT NULL,
	"key_type" text COLLATE "pg_catalog"."default" NOT NULL,
	"description" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 2
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_check" CHECK((expires_at > created_at));

/*
Statement 3
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_check1" CHECK(((revoked_at IS NULL) OR (revoked_at >= created_at)));

/*
Statement 4
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_key_type_check" CHECK((key_type = ANY (ARRAY['USER'::text, 'ORG'::text])));

/*
Statement 5
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX api_keys_id_key_type_key ON app.api_keys USING btree (id, key_type);

/*
Statement 6
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_id_key_type_key" UNIQUE USING INDEX "api_keys_id_key_type_key";

/*
Statement 7
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX api_keys_key_hash_key ON app.api_keys USING btree (key_hash);

/*
Statement 8
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_key_hash_key" UNIQUE USING INDEX "api_keys_key_hash_key";

/*
Statement 9
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX api_keys_pkey ON app.api_keys USING btree (id);

/*
Statement 10
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_pkey" PRIMARY KEY USING INDEX "api_keys_pkey";

/*
Statement 11
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."login_sessions" (
	"user_id" uuid NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"expires_at" timestamp with time zone DEFAULT (now() + '24:00:00'::interval) NOT NULL,
	"session_key" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 12
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX login_sessions_pkey ON app.login_sessions USING btree (session_key);

/*
Statement 13
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."login_sessions" ADD CONSTRAINT "login_sessions_pkey" PRIMARY KEY USING INDEX "login_sessions_pkey";

/*
Statement 14
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX login_sessions_user_id_idx ON app.login_sessions USING btree (user_id);

/*
Statement 15
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."magic_links" (
	"id" uuid NOT NULL,
	"user_id" uuid NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"expires_at" timestamp with time zone NOT NULL,
	"consumed_at" timestamp with time zone,
	"email" text COLLATE "pg_catalog"."default" NOT NULL,
	"digest" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 16
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX magic_links_pkey ON app.magic_links USING btree (id);

/*
Statement 17
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."magic_links" ADD CONSTRAINT "magic_links_pkey" PRIMARY KEY USING INDEX "magic_links_pkey";

/*
Statement 18
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX magic_links_user_id_idx ON app.magic_links USING btree (user_id, created_at DESC);

/*
Statement 19
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."permissions" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"name" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 20
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX permissions_name_key ON app.permissions USING btree (name);

/*
Statement 21
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ADD CONSTRAINT "permissions_name_key" UNIQUE USING INDEX "permissions_name_key";

/*
Statement 22
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX permissions_pkey ON app.permissions USING btree (id);

/*
Statement 23
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ADD CONSTRAINT "permissions_pkey" PRIMARY KEY USING INDEX "permissions_pkey";

/*
Statement 24
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."role_permissions" (
	"permission_id" uuid NOT NULL,
	"role_id" uuid NOT NULL
);

/*
Statement 25
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ADD CONSTRAINT "role_permissions_permission_id_fkey" FOREIGN KEY (permission_id) REFERENCES permissions(id) ON DELETE CASCADE NOT VALID;

/*
Statement 26
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" VALIDATE CONSTRAINT "role_permissions_permission_id_fkey";

/*
Statement 27
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX role_permissions_pkey ON app.role_permissions USING btree (permission_id, role_id);

/*
Statement 28
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ADD CONSTRAINT "role_permissions_pkey" PRIMARY KEY USING INDEX "role_permissions_pkey";

/*
Statement 29
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."roles" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"active" boolean DEFAULT true NOT NULL,
	"new_user_default" boolean DEFAULT false NOT NULL,
	"name" text COLLATE "pg_catalog"."default" NOT NULL,
	"description" text COLLATE "pg_catalog"."default" DEFAULT 'give a short description'::text NOT NULL
);

/*
Statement 30
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX roles_name_key ON app.roles USING btree (name);

/*
Statement 31
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD CONSTRAINT "roles_name_key" UNIQUE USING INDEX "roles_name_key";

/*
Statement 32
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX roles_pkey ON app.roles USING btree (id);

/*
Statement 33
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD CONSTRAINT "roles_pkey" PRIMARY KEY USING INDEX "roles_pkey";

/*
Statement 34
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ADD CONSTRAINT "role_permissions_role_id_fkey" FOREIGN KEY (role_id) REFERENCES roles(id) ON DELETE CASCADE NOT VALID;

/*
Statement 35
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" VALIDATE CONSTRAINT "role_permissions_role_id_fkey";

/*
Statement 36
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."user_api_keys" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"api_key_id" uuid NOT NULL,
	"user_id" uuid NOT NULL,
	"api_key_type" text COLLATE "pg_catalog"."default" DEFAULT 'USER'::text NOT NULL
);

/*
Statement 37
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_api_key_type_check" CHECK((api_key_type = 'USER'::text));

/*
Statement 38
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_api_key_id_api_key_type_fkey" FOREIGN KEY (api_key_id, api_key_type) REFERENCES api_keys(id, key_type) ON DELETE CASCADE NOT VALID;

/*
Statement 39
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" VALIDATE CONSTRAINT "user_api_keys_api_key_id_api_key_type_fkey";

/*
Statement 40
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX user_api_keys_api_key_id_key ON app.user_api_keys USING btree (api_key_id);

/*
Statement 41
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_api_key_id_key" UNIQUE USING INDEX "user_api_keys_api_key_id_key";

/*
Statement 42
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX user_api_keys_pkey ON app.user_api_keys USING btree (id);

/*
Statement 43
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_pkey" PRIMARY KEY USING INDEX "user_api_keys_pkey";

/*
Statement 44
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX user_api_keys_user_id_idx ON app.user_api_keys USING btree (user_id);

/*
Statement 45
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."user_roles" (
	"user_id" uuid NOT NULL,
	"role_id" uuid NOT NULL
);

/*
Statement 46
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" ADD CONSTRAINT "user_roles_role_id_fkey" FOREIGN KEY (role_id) REFERENCES roles(id) ON DELETE CASCADE NOT VALID;

/*
Statement 47
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" VALIDATE CONSTRAINT "user_roles_role_id_fkey";

/*
Statement 48
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX user_roles_pkey ON app.user_roles USING btree (user_id, role_id);

/*
Statement 49
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" ADD CONSTRAINT "user_roles_pkey" PRIMARY KEY USING INDEX "user_roles_pkey";

/*
Statement 50
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX user_roles_role_idx ON app.user_roles USING btree (role_id);

/*
Statement 51
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."users" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"last_login_at" timestamp with time zone,
	"active" boolean DEFAULT true NOT NULL,
	"email" text COLLATE "pg_catalog"."default" NOT NULL,
	"name" text COLLATE "pg_catalog"."default" NOT NULL,
	"time_zone" text COLLATE "pg_catalog"."default" DEFAULT 'UTC'::text NOT NULL
);

/*
Statement 52
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."users" ADD CONSTRAINT "users_email_check" CHECK((email <> ''::text));

/*
Statement 53
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."users" ADD CONSTRAINT "users_email_check1" CHECK((email !~ '^\s|\s$'::text));

/*
Statement 54
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX users_pkey ON app.users USING btree (id);

/*
Statement 55
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."users" ADD CONSTRAINT "users_pkey" PRIMARY KEY USING INDEX "users_pkey";

/*
Statement 56
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX users_lower_email_key ON app.users USING btree (lower(email));

/*
Statement 57
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."login_sessions" ADD CONSTRAINT "login_sessions_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;

/*
Statement 58
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."login_sessions" VALIDATE CONSTRAINT "login_sessions_user_id_fkey";

/*
Statement 59
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."magic_links" ADD CONSTRAINT "magic_links_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;

/*
Statement 60
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."magic_links" VALIDATE CONSTRAINT "magic_links_user_id_fkey";

/*
Statement 61
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) NOT VALID;

/*
Statement 62
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" VALIDATE CONSTRAINT "user_api_keys_user_id_fkey";

/*
Statement 63
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" ADD CONSTRAINT "user_roles_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;

/*
Statement 64
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" VALIDATE CONSTRAINT "user_roles_user_id_fkey";

/*
Statement 65
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE CONSTRAINT TRIGGER users_time_zone_check AFTER INSERT ON app.users NOT DEFERRABLE INITIALLY IMMEDIATE FOR EACH ROW EXECUTE FUNCTION users_time_zone_check();

/*
Statement 66
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE CONSTRAINT TRIGGER users_time_zone_update_check AFTER UPDATE OF time_zone ON app.users NOT DEFERRABLE INITIALLY IMMEDIATE FOR EACH ROW WHEN ((old.time_zone IS DISTINCT FROM new.time_zone)) EXECUTE FUNCTION users_time_zone_check();

/*
Added by hand, as pg-schema-diff doesn't diff data: the admin role schema/auth/roles.sql inserts
*/
INSERT INTO "app"."roles"(name, description) VALUES ('admin', 'Has all permissions and cannot be modified');
