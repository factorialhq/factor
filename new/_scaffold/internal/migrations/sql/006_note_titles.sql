/*
Statement 0
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" ADD COLUMN "title" text COLLATE "pg_catalog"."default";

-- written by hand, as pg-schema-diff writes no updates: a note from before titles gets its first line as one
UPDATE "app"."notes" SET "title" = coalesce(nullif(btrim(left(split_part(btrim("body", E' \t\r\n'), E'\n', 1), 200), E' \t\r\n'), ''), 'Untitled');
ALTER TABLE "app"."notes" ALTER COLUMN "title" SET NOT NULL;

/*
Statement 1
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" ADD CONSTRAINT "notes_title_check" CHECK((title <> ''::text)) NOT VALID;

/*
Statement 2
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "app"."notes" VALIDATE CONSTRAINT "notes_title_check";
