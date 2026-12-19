/*
Statement 0
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."password_credentials" (
	"user_id" uuid NOT NULL,
	"last_failed_at" timestamp with time zone,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"failed_attempts" integer DEFAULT 0 NOT NULL,
	"password_hash" text COLLATE "pg_catalog"."default" NOT NULL
);

/*
Statement 1
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."password_credentials" ADD CONSTRAINT "password_credentials_failed_attempts_check" CHECK((failed_attempts >= 0));

/*
Statement 2
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."password_credentials" ADD CONSTRAINT "password_credentials_password_hash_check" CHECK((password_hash ~~ '$argon2id$%'::text));

/*
Statement 3
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT DELETE ON "app"."password_credentials" TO "scaffold_app";

/*
Statement 4
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT INSERT ON "app"."password_credentials" TO "scaffold_app";

/*
Statement 5
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT SELECT ON "app"."password_credentials" TO "scaffold_app";

/*
Statement 6
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
GRANT UPDATE ON "app"."password_credentials" TO "scaffold_app";

/*
Statement 7
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX password_credentials_pkey ON app.password_credentials USING btree (user_id);

/*
Statement 8
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."password_credentials" ADD CONSTRAINT "password_credentials_pkey" PRIMARY KEY USING INDEX "password_credentials_pkey";

/*
Statement 9
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."password_credentials" ADD CONSTRAINT "password_credentials_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;

/*
Statement 10
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."password_credentials" VALIDATE CONSTRAINT "password_credentials_user_id_fkey";
