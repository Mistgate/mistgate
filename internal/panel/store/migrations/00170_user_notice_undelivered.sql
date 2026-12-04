-- A person's history lists and counts the notices that were never delivered (result dropped or unlinked) by person: those rows are a
-- small part of the journal, so an index of just them (store/user_notice.go, userNoticeUndelivered) keeps that read to the rows it
-- returns instead of the person's whole journal. The condition is the one of the queries, word for word, or SQLite will not use it.

-- +goose Up
CREATE INDEX user_notice_undelivered ON user_notice (user_id, created_at, id) WHERE result IN ('dropped', 'unlinked');

-- +goose Down
DROP INDEX user_notice_undelivered;
