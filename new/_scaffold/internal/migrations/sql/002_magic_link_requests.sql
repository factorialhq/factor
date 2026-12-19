/*
Statement 0
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
CREATE TABLE "app"."magic_link_requests" (
	"user_id" uuid NOT NULL,
	"requested_at" timestamp with time zone DEFAULT now() NOT NULL
);

/*
Statement 1
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX magic_link_requests_pkey ON app.magic_link_requests USING btree (user_id);

/*
Statement 2
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."magic_link_requests" ADD CONSTRAINT "magic_link_requests_pkey" PRIMARY KEY USING INDEX "magic_link_requests_pkey";

/*
Statement 3
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."magic_link_requests" ADD CONSTRAINT "magic_link_requests_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE NOT VALID;

/*
Statement 4
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."magic_link_requests" VALIDATE CONSTRAINT "magic_link_requests_user_id_fkey";
