CREATE TABLE hits (
  day TEXT NOT NULL, kind TEXT NOT NULL, path TEXT NOT NULL, src TEXT NOT NULL,
  country TEXT NOT NULL, lang TEXT NOT NULL, os TEXT NOT NULL, n INTEGER NOT NULL,
  PRIMARY KEY (day, kind, path, src, country, lang, os)
) WITHOUT ROWID;
