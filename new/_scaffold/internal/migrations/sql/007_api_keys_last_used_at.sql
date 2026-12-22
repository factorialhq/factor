/*
Statement 0
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."api_keys" ADD COLUMN "last_used_at" timestamp with time zone;
