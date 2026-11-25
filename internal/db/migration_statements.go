package db

import (
	"fmt"
	"regexp"
	"strings"

	"modernc.org/libc"
	sqlitelib "modernc.org/sqlite/lib"
)

// splitStatements splits a migration file into its SQL statements.
//
// SQLite's own sqlite3_complete decides where a statement ends, so a ';' in a
// string, a comment or a CREATE TRIGGER body never splits one. A hand-written
// splitter would have to re-learn those rules and would drift from them.
func splitStatements(sql string) ([]string, error) {
	tls := libc.NewTLS()
	defer tls.Close()

	var out []string
	start := 0
	for i := 0; i < len(sql); i++ {
		if sql[i] != ';' {
			continue
		}
		complete, err := sqliteComplete(tls, sql[start:i+1])
		if err != nil {
			return nil, err
		}
		if complete {
			out = appendStatement(out, sql[start:i+1])
			start = i + 1
		}
	}
	return appendStatement(out, sql[start:]), nil
}

func sqliteComplete(tls *libc.TLS, s string) (bool, error) {
	p, err := libc.CString(s)
	if err != nil {
		return false, fmt.Errorf("split migration: %w", err)
	}
	defer libc.Xfree(tls, p)
	return sqlitelib.Xsqlite3_complete(tls, p) != 0, nil
}

// appendStatement keeps a chunk only when it holds SQL, not just comments and
// blank space.
func appendStatement(out []string, chunk string) []string {
	if stripLeadingComments(chunk) == "" || stripLeadingComments(chunk) == ";" {
		return out
	}
	return append(out, chunk)
}

// stripLeadingComments removes the blank space and comments before the first
// SQL token.
func stripLeadingComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "--"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
			} else {
				return ""
			}
		case strings.HasPrefix(s, "/*"):
			if i := strings.Index(s, "*/"); i >= 0 {
				s = s[i+2:]
			} else {
				return ""
			}
		default:
			return s
		}
	}
}

var (
	addColumnStmt  = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+\S+\s+ADD\s+(?:COLUMN\s+)?["` + "`" + `]?(\w+)`)
	dropColumnStmt = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+\S+\s+DROP\s+(?:COLUMN\s+)?["` + "`" + `]?(\w+)`)
	createStmt     = regexp.MustCompile(`(?is)^CREATE\s+(?:UNIQUE\s+|TEMP\s+|TEMPORARY\s+|VIRTUAL\s+)?(TABLE|INDEX|VIEW|TRIGGER)\s+(?:IF\s+NOT\s+EXISTS\s+)?["` + "`" + `]?(\w+)`)
)

// statementAlreadyApplied reports whether err proves that the change this one
// statement makes is already in the schema. The proof is exact: the error must
// name the same object the statement adds, creates or drops. Any other error,
// on any other statement, is a real failure.
func statementAlreadyApplied(stmt string, err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	sql := stripLeadingComments(stmt)
	if m := addColumnStmt.FindStringSubmatch(sql); m != nil {
		return namesObject(msg, `duplicate column name: `, m[1], ``)
	}
	if m := dropColumnStmt.FindStringSubmatch(sql); m != nil {
		return namesObject(msg, `no such column: `, m[1], ``)
	}
	if m := createStmt.FindStringSubmatch(sql); m != nil {
		return namesObject(msg, m[1]+` `, m[2], ` already exists`)
	}
	return false
}

// namesObject reports whether msg holds prefix, then exactly name (bare or
// double-quoted), then suffix. A longer name that only starts with name does
// not match.
func namesObject(msg, prefix, name, suffix string) bool {
	q := regexp.QuoteMeta
	return regexp.MustCompile(`(?i)` + q(prefix) + `"?` + q(name) + `"?` + q(suffix) + `(?:\W|$)`).MatchString(msg)
}
