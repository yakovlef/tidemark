CREATE TABLE notes (
	id       TEXT PRIMARY KEY REFERENCES segments(id) ON DELETE CASCADE,
	vault    TEXT NOT NULL DEFAULT '',
	tags     TEXT NOT NULL DEFAULT '',
	replaces TEXT NOT NULL DEFAULT ''
);

CREATE INDEX notes_replaces ON notes(replaces);
