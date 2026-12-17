package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ErrIDNotFound is returned when no row has the id or an id starting with the prefix, and
// ErrIDAmbiguous when more than one row starts with it.
var (
	ErrIDNotFound  = errors.New("no row has this id")
	ErrIDAmbiguous = errors.New("more than one row starts with this id; give more characters")
)

// idPrefixTables lists the tables whose ids chat commands may shorten. A table name never
// comes from input.
var idPrefixTables = map[string]bool{
	"inspiration_ideas":     true,
	"agency_decisions":      true,
	"agency_grant_requests": true,
	"agency_rule_proposals": true,
}

// resolveIDPrefix returns the id of the row whose id is prefix, or else of the one row whose
// id starts with the hex prefix. Chat messages show short ids so the operator can type them.
func resolveIDPrefix(ctx context.Context, q Querier, table, prefix string) (string, error) {
	if !idPrefixTables[table] {
		return "", errors.New("table does not take short ids: " + table)
	}
	prefix = strings.TrimSpace(prefix)
	var exact string
	switch err := q.QueryRowContext(ctx, `SELECT id FROM `+table+` WHERE id = ?`, prefix).Scan(&exact); {
	case err == nil:
		return exact, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	prefix = strings.ToLower(prefix)
	if prefix == "" || strings.Trim(prefix, "0123456789abcdef") != "" {
		return "", ErrIDNotFound
	}
	rows, err := q.QueryContext(ctx, `SELECT id FROM `+table+` WHERE substr(id, 1, ?) = ? LIMIT 2`, len(prefix), prefix)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		return "", ErrIDNotFound
	case 1:
		return ids[0], nil
	default:
		return "", ErrIDAmbiguous
	}
}
