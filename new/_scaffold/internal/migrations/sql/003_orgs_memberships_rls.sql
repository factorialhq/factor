/*
Statement 0
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE OR REPLACE FUNCTION app.current_app_user_id()
 RETURNS uuid
 LANGUAGE sql
 STABLE
AS $function$ select nullif(current_setting('app.user_id', true), '')::uuid $function$
;

/*
Statement 1
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE OR REPLACE FUNCTION app.current_org_id()
 RETURNS uuid
 LANGUAGE sql
 STABLE
AS $function$ select nullif(current_setting('app.org_id', true), '')::uuid $function$
;

/*
Statement 2
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER INDEX "app"."api_keys_key_hash_key" RENAME TO "pgschemadiff_tmpidx_api_keys_key_hash_ke_ysfAKu3rThen50hXaEDm3Q";

/*
Statement 3
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER INDEX "app"."permissions_name_key" RENAME TO "pgschemadiff_tmpidx_permissions_name_key_fGmfRmljQaO3$IqWEgWvQQ";

/*
Statement 4
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER INDEX "app"."roles_name_key" RENAME TO "pgschemadiff_tmpidx_roles_name_key_XyKOKxmjS8ydmjrcsDPnIw";

/*
Statement 5
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD COLUMN "org_id" uuid DEFAULT current_org_id() NOT NULL;

/*
Statement 6
  - AUTHZ_UPDATE: Adding a permissive policy could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "api_keys_org" ON "app"."api_keys"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 7
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."api_keys" TO "scaffold_app";

/*
Statement 8
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."api_keys" TO "scaffold_app";

/*
Statement 9
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."api_keys" TO "scaffold_app";

/*
Statement 10
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."api_keys" TO "scaffold_app";

/*
Statement 11
  - AUTHZ_UPDATE: Enabling RLS on a table could cause queries to fail if not correctly configured.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ENABLE ROW LEVEL SECURITY;

/*
Statement 12
  - ACQUIRES_SHARE_LOCK: Non-concurrent index creates will lock out writes to the table during the duration of the index build.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX api_keys_id_org_id_key ON app.api_keys USING btree (id, org_id);

/*
Statement 13
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_id_org_id_key" UNIQUE USING INDEX "api_keys_id_org_id_key";

/*
Statement 14
  - ACQUIRES_SHARE_LOCK: Non-concurrent index creates will lock out writes to the table during the duration of the index build.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX api_keys_key_hash_key ON app.api_keys USING btree (org_id, key_hash);

/*
Statement 15
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_key_hash_key" UNIQUE USING INDEX "api_keys_key_hash_key";

/*
Statement 16
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."login_sessions" ADD COLUMN "org_id" uuid;

/*
Statement 17
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."login_sessions" TO "scaffold_app";

/*
Statement 18
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."login_sessions" TO "scaffold_app";

/*
Statement 19
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."login_sessions" TO "scaffold_app";

/*
Statement 20
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."login_sessions" TO "scaffold_app";

/*
Statement 21
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."magic_link_requests" TO "scaffold_app";

/*
Statement 22
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."magic_link_requests" TO "scaffold_app";

/*
Statement 23
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."magic_link_requests" TO "scaffold_app";

/*
Statement 24
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."magic_link_requests" TO "scaffold_app";

/*
Statement 25
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."magic_links" TO "scaffold_app";

/*
Statement 26
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."magic_links" TO "scaffold_app";

/*
Statement 27
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."magic_links" TO "scaffold_app";

/*
Statement 28
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."magic_links" TO "scaffold_app";

/*
Statement 29
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."memberships" (
	"org_id" uuid DEFAULT current_org_id() NOT NULL,
	"user_id" uuid NOT NULL,
	"role_id" uuid NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL
);

/*
Statement 30
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "memberships_org" ON "app"."memberships"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 31
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "memberships_own" ON "app"."memberships"
	AS PERMISSIVE
	FOR SELECT
	TO PUBLIC
	USING (((current_org_id() IS NULL) AND (user_id = current_app_user_id())));

/*
Statement 32
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" ENABLE ROW LEVEL SECURITY;

/*
Statement 33
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."memberships" TO "scaffold_app";

/*
Statement 34
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."memberships" TO "scaffold_app";

/*
Statement 35
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."memberships" TO "scaffold_app";

/*
Statement 36
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."memberships" TO "scaffold_app";

/*
Statement 37
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX memberships_pkey ON app.memberships USING btree (org_id, user_id);

/*
Statement 38
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" ADD CONSTRAINT "memberships_pkey" PRIMARY KEY USING INDEX "memberships_pkey";

/*
Statement 39
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX memberships_role_id_idx ON app.memberships USING btree (role_id);

/*
Statement 40
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX memberships_user_id_idx ON app.memberships USING btree (user_id, created_at);

/*
Statement 41
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."notes" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"org_id" uuid DEFAULT current_org_id() NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"body" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 42
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" ADD CONSTRAINT "notes_body_check" CHECK((body <> ''::text));

/*
Statement 43
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "notes_org" ON "app"."notes"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 44
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" ENABLE ROW LEVEL SECURITY;

/*
Statement 45
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."notes" TO "scaffold_app";

/*
Statement 46
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."notes" TO "scaffold_app";

/*
Statement 47
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."notes" TO "scaffold_app";

/*
Statement 48
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."notes" TO "scaffold_app";

/*
Statement 49
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX notes_pkey ON app.notes USING btree (id);

/*
Statement 50
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" ADD CONSTRAINT "notes_pkey" PRIMARY KEY USING INDEX "notes_pkey";

/*
Statement 51
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE INDEX notes_org_id_idx ON app.notes USING btree (org_id, created_at);

/*
Statement 52
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."orgs" (
	"id" uuid DEFAULT uuidv7() NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"name" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 53
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."orgs" ADD CONSTRAINT "orgs_name_check" CHECK((name <> ''::text));

/*
Statement 54
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "orgs_current" ON "app"."orgs"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((id = current_org_id()));

/*
Statement 55
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."orgs" ENABLE ROW LEVEL SECURITY;

/*
Statement 56
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."orgs" TO "scaffold_app";

/*
Statement 57
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."orgs" TO "scaffold_app";

/*
Statement 58
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."orgs" TO "scaffold_app";

/*
Statement 59
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."orgs" TO "scaffold_app";

/*
Statement 60
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX orgs_pkey ON app.orgs USING btree (id);

/*
Statement 61
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."orgs" ADD CONSTRAINT "orgs_pkey" PRIMARY KEY USING INDEX "orgs_pkey";

/*
Statement 62
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD CONSTRAINT "api_keys_org_id_fkey" FOREIGN KEY (org_id) REFERENCES orgs(id) ON DELETE CASCADE NOT VALID;

/*
Statement 63
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" VALIDATE CONSTRAINT "api_keys_org_id_fkey";

/*
Statement 64
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."login_sessions" ADD CONSTRAINT "login_sessions_org_id_fkey" FOREIGN KEY (org_id) REFERENCES orgs(id) ON DELETE SET NULL NOT VALID;

/*
Statement 65
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."login_sessions" VALIDATE CONSTRAINT "login_sessions_org_id_fkey";

/*
Statement 66
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" ADD CONSTRAINT "memberships_org_id_fkey" FOREIGN KEY (org_id) REFERENCES orgs(id) ON DELETE CASCADE NOT VALID;

/*
Statement 67
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" VALIDATE CONSTRAINT "memberships_org_id_fkey";

/*
Statement 68
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" ADD CONSTRAINT "notes_org_id_fkey" FOREIGN KEY (org_id) REFERENCES orgs(id) ON DELETE CASCADE NOT VALID;

/*
Statement 69
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" VALIDATE CONSTRAINT "notes_org_id_fkey";

/*
Statement 70
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ADD COLUMN "org_id" uuid DEFAULT current_org_id() NOT NULL;

/*
Statement 71
  - AUTHZ_UPDATE: Adding a permissive policy could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "permissions_org" ON "app"."permissions"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 72
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."permissions" TO "scaffold_app";

/*
Statement 73
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."permissions" TO "scaffold_app";

/*
Statement 74
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."permissions" TO "scaffold_app";

/*
Statement 75
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."permissions" TO "scaffold_app";

/*
Statement 76
  - AUTHZ_UPDATE: Enabling RLS on a table could cause queries to fail if not correctly configured.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ENABLE ROW LEVEL SECURITY;

/*
Statement 77
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ADD CONSTRAINT "permissions_org_id_fkey" FOREIGN KEY (org_id) REFERENCES orgs(id) ON DELETE CASCADE NOT VALID;

/*
Statement 78
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" VALIDATE CONSTRAINT "permissions_org_id_fkey";

/*
Statement 79
  - ACQUIRES_SHARE_LOCK: Non-concurrent index creates will lock out writes to the table during the duration of the index build.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX permissions_id_org_id_key ON app.permissions USING btree (id, org_id);

/*
Statement 80
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ADD CONSTRAINT "permissions_id_org_id_key" UNIQUE USING INDEX "permissions_id_org_id_key";

/*
Statement 81
  - ACQUIRES_SHARE_LOCK: Non-concurrent index creates will lock out writes to the table during the duration of the index build.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX permissions_name_key ON app.permissions USING btree (org_id, name);

/*
Statement 82
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" ADD CONSTRAINT "permissions_name_key" UNIQUE USING INDEX "permissions_name_key";

/*
Statement 83
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ADD COLUMN "org_id" uuid DEFAULT current_org_id() NOT NULL;

/*
Statement 84
  - AUTHZ_UPDATE: Adding a permissive policy could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "role_permissions_org" ON "app"."role_permissions"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 85
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."role_permissions" TO "scaffold_app";

/*
Statement 86
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."role_permissions" TO "scaffold_app";

/*
Statement 87
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."role_permissions" TO "scaffold_app";

/*
Statement 88
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."role_permissions" TO "scaffold_app";

/*
Statement 89
  - AUTHZ_UPDATE: Enabling RLS on a table could cause queries to fail if not correctly configured.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ENABLE ROW LEVEL SECURITY;

/*
Statement 90
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ADD CONSTRAINT "role_permissions_permission_org_fkey" FOREIGN KEY (permission_id, org_id) REFERENCES permissions(id, org_id) ON DELETE CASCADE NOT VALID;

/*
Statement 91
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" VALIDATE CONSTRAINT "role_permissions_permission_org_fkey";

/*
Statement 92
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD COLUMN "org_id" uuid DEFAULT current_org_id() NOT NULL;

/*
Statement 93
  - AUTHZ_UPDATE: Adding a permissive policy could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "user_api_keys_org" ON "app"."user_api_keys"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 94
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."user_api_keys" TO "scaffold_app";

/*
Statement 95
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."user_api_keys" TO "scaffold_app";

/*
Statement 96
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."user_api_keys" TO "scaffold_app";

/*
Statement 97
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."user_api_keys" TO "scaffold_app";

/*
Statement 98
  - AUTHZ_UPDATE: Enabling RLS on a table could cause queries to fail if not correctly configured.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ENABLE ROW LEVEL SECURITY;

/*
Statement 99
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_api_key_org_fkey" FOREIGN KEY (api_key_id, org_id) REFERENCES api_keys(id, org_id) ON DELETE CASCADE NOT VALID;

/*
Statement 100
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" VALIDATE CONSTRAINT "user_api_keys_api_key_org_fkey";

/*
Statement 101
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" ADD CONSTRAINT "user_api_keys_membership_fkey" FOREIGN KEY (org_id, user_id) REFERENCES memberships(org_id, user_id) ON DELETE CASCADE NOT VALID;

/*
Statement 102
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_api_keys" VALIDATE CONSTRAINT "user_api_keys_membership_fkey";

/*
Statement 103
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" DROP CONSTRAINT "user_roles_role_id_fkey";

/*
Statement 104
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD COLUMN "org_id" uuid DEFAULT current_org_id();

/*
Statement 105
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD CONSTRAINT "roles_org_id_check" CHECK((org_id IS NOT NULL)) NOT VALID;

/*
Statement 106
  - AUTHZ_UPDATE: Adding a permissive policy could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE POLICY "roles_org" ON "app"."roles"
	AS PERMISSIVE
	FOR ALL
	TO PUBLIC
	USING ((org_id = current_org_id()));

/*
Statement 107
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."roles" TO "scaffold_app";

/*
Statement 108
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."roles" TO "scaffold_app";

/*
Statement 109
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."roles" TO "scaffold_app";

/*
Statement 110
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."roles" TO "scaffold_app";

/*
Statement 111
  - AUTHZ_UPDATE: Enabling RLS on a table could cause queries to fail if not correctly configured.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ENABLE ROW LEVEL SECURITY;

/*
Statement 112
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD CONSTRAINT "roles_org_id_fkey" FOREIGN KEY (org_id) REFERENCES orgs(id) ON DELETE CASCADE NOT VALID;

/*
Statement 113
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" VALIDATE CONSTRAINT "roles_org_id_fkey";

/*
Statement 114
  - ACQUIRES_SHARE_LOCK: Non-concurrent index creates will lock out writes to the table during the duration of the index build.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX roles_id_org_id_key ON app.roles USING btree (id, org_id);

/*
Statement 115
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD CONSTRAINT "roles_id_org_id_key" UNIQUE USING INDEX "roles_id_org_id_key";

/*
Statement 116
  - ACQUIRES_SHARE_LOCK: Non-concurrent index creates will lock out writes to the table during the duration of the index build.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX roles_name_key ON app.roles USING btree (org_id, name);

/*
Statement 117
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" ADD CONSTRAINT "roles_name_key" UNIQUE USING INDEX "roles_name_key";

/*
Statement 118
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" ADD CONSTRAINT "memberships_role_id_org_id_fkey" FOREIGN KEY (role_id, org_id) REFERENCES roles(id, org_id) NOT VALID;

/*
Statement 119
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" VALIDATE CONSTRAINT "memberships_role_id_org_id_fkey";

/*
Statement 120
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" ADD CONSTRAINT "role_permissions_role_org_fkey" FOREIGN KEY (role_id, org_id) REFERENCES roles(id, org_id) ON DELETE CASCADE NOT VALID;

/*
Statement 121
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."role_permissions" VALIDATE CONSTRAINT "role_permissions_role_org_fkey";

/*
Statement 122
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."user_roles" DROP CONSTRAINT "user_roles_user_id_fkey";

/*
Statement 123
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."users" TO "scaffold_app";

/*
Statement 124
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."users" TO "scaffold_app";

/*
Statement 125
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."users" TO "scaffold_app";

/*
Statement 126
  - AUTHZ_UPDATE: Granting privileges could allow unauthorized access to data.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."users" TO "scaffold_app";

/*
Statement 127
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" ADD CONSTRAINT "memberships_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;

/*
Statement 128
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."memberships" VALIDATE CONSTRAINT "memberships_user_id_fkey";

/*
Statement 129
  - ACQUIRES_ACCESS_EXCLUSIVE_LOCK: Index drops will lock out all accesses to the table. They should be fast.
  - INDEX_DROPPED: Dropping this index means queries that use this index might perform worse because they will no longer will be able to leverage it.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" DROP CONSTRAINT "pgschemadiff_tmpidx_api_keys_key_hash_ke_ysfAKu3rThen50hXaEDm3Q";

/*
Statement 130
  - ACQUIRES_ACCESS_EXCLUSIVE_LOCK: Index drops will lock out all accesses to the table. They should be fast.
  - INDEX_DROPPED: Dropping this index means queries that use this index might perform worse because they will no longer will be able to leverage it.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."permissions" DROP CONSTRAINT "pgschemadiff_tmpidx_permissions_name_key_fGmfRmljQaO3$IqWEgWvQQ";

/*
Statement 131
  - ACQUIRES_ACCESS_EXCLUSIVE_LOCK: Index drops will lock out all accesses to the table. They should be fast.
  - INDEX_DROPPED: Dropping this index means queries that use this index might perform worse because they will no longer will be able to leverage it.
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."roles" DROP CONSTRAINT "pgschemadiff_tmpidx_roles_name_key_XyKOKxmjS8ydmjrcsDPnIw";

/*
Statement 132
  - DELETES_DATA: Deletes all rows in the table (and the table itself)
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
DROP TABLE "app"."user_roles";
