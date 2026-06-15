// Code organization: part of package tools, split from data.go (~500-line cap).

package tools

import (
	"fmt"
	"strconv"
	"strings"
)

type predicateTokenKind int

const (
	predicateTokenEOF predicateTokenKind = iota
	predicateTokenIdent
	predicateTokenOp
	predicateTokenString
	predicateTokenNumber
	predicateTokenAnd
	predicateTokenNull
	predicateTokenBool
)

type predicateToken struct {
	kind predicateTokenKind
	text string
}

func buildAgentWhereClause(input string, validCols map[string]bool) (string, []any, error) {
	tokens, err := tokenizePredicate(input)
	if err != nil {
		return "", nil, err
	}
	p := predicateParser{tokens: tokens, validCols: validCols}
	return p.parse()
}

type predicateParser struct {
	tokens    []predicateToken
	pos       int
	validCols map[string]bool
}

func (p *predicateParser) parse() (string, []any, error) {
	var clauses []string
	var args []any
	for {
		clause, arg, err := p.parsePredicate()
		if err != nil {
			return "", nil, err
		}
		clauses = append(clauses, clause)
		args = append(args, arg)

		if p.peek().kind == predicateTokenEOF {
			break
		}
		if p.peek().kind != predicateTokenAnd {
			return "", nil, fmt.Errorf("only AND-conjoined predicates are supported")
		}
		p.next()
		if p.peek().kind == predicateTokenEOF {
			return "", nil, fmt.Errorf("predicate missing after AND")
		}
	}
	return strings.Join(clauses, " AND "), args, nil
}

func (p *predicateParser) parsePredicate() (string, any, error) {
	col := p.next()
	if col.kind != predicateTokenIdent {
		return "", nil, fmt.Errorf("predicate must start with a column name")
	}
	if !validIdentifier.MatchString(col.text) || !p.validCols[col.text] {
		return "", nil, fmt.Errorf("column %q is not registered for this table", col.text)
	}

	op := p.next()
	if op.kind != predicateTokenOp {
		return "", nil, fmt.Errorf("column %q is missing a comparison operator", col.text)
	}

	value := p.next()
	arg, err := predicateValue(value)
	if err != nil {
		return "", nil, err
	}
	if strings.EqualFold(op.text, "LIKE") {
		if value.kind != predicateTokenString {
			return "", nil, fmt.Errorf("LIKE requires a quoted string value")
		}
	}
	return fmt.Sprintf("%s %s ?", quoteIdentifier(col.text), strings.ToUpper(op.text)), arg, nil
}

func (p *predicateParser) peek() predicateToken {
	if p.pos >= len(p.tokens) {
		return predicateToken{kind: predicateTokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *predicateParser) next() predicateToken {
	token := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return token
}

func predicateValue(token predicateToken) (any, error) {
	switch token.kind {
	case predicateTokenString:
		return token.text, nil
	case predicateTokenNumber:
		if strings.Contains(token.text, ".") {
			val, err := strconv.ParseFloat(token.text, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid numeric literal %q", token.text)
			}
			return val, nil
		}
		val, err := strconv.ParseInt(token.text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid numeric literal %q", token.text)
		}
		return val, nil
	case predicateTokenBool:
		return strings.EqualFold(token.text, "true"), nil
	case predicateTokenNull:
		return nil, nil
	default:
		return nil, fmt.Errorf("comparison value must be a quoted string, number, boolean, or null")
	}
}

func tokenizePredicate(input string) ([]predicateToken, error) {
	var tokens []predicateToken
	for i := 0; i < len(input); {
		ch := input[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if isPredicateIdentStart(ch) {
			start := i
			i++
			for i < len(input) && isPredicateIdentPart(input[i]) {
				i++
			}
			text := input[start:i]
			switch {
			case strings.EqualFold(text, "AND"):
				tokens = append(tokens, predicateToken{kind: predicateTokenAnd, text: text})
			case strings.EqualFold(text, "LIKE"):
				tokens = append(tokens, predicateToken{kind: predicateTokenOp, text: text})
			case strings.EqualFold(text, "NULL"):
				tokens = append(tokens, predicateToken{kind: predicateTokenNull, text: text})
			case strings.EqualFold(text, "TRUE"), strings.EqualFold(text, "FALSE"):
				tokens = append(tokens, predicateToken{kind: predicateTokenBool, text: text})
			default:
				tokens = append(tokens, predicateToken{kind: predicateTokenIdent, text: text})
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			text, next, err := scanPredicateString(input, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, predicateToken{kind: predicateTokenString, text: text})
			i = next
			continue
		}
		if ch == '-' || (ch >= '0' && ch <= '9') {
			text, next, err := scanPredicateNumber(input, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, predicateToken{kind: predicateTokenNumber, text: text})
			i = next
			continue
		}
		if token, next, ok := scanPredicateOperator(input, i); ok {
			tokens = append(tokens, token)
			i = next
			continue
		}
		return nil, fmt.Errorf("unsupported token near %q", input[i:])
	}
	tokens = append(tokens, predicateToken{kind: predicateTokenEOF})
	return tokens, nil
}

func scanPredicateOperator(input string, pos int) (predicateToken, int, bool) {
	for _, op := range []string{"!=", "<=", ">=", "=", "<", ">"} {
		if strings.HasPrefix(input[pos:], op) {
			return predicateToken{kind: predicateTokenOp, text: op}, pos + len(op), true
		}
	}
	return predicateToken{}, pos, false
}

func scanPredicateString(input string, pos int) (string, int, error) {
	quote := input[pos]
	var b strings.Builder
	for i := pos + 1; i < len(input); i++ {
		ch := input[i]
		if ch == quote {
			if quote == '\'' && i+1 < len(input) && input[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), i + 1, nil
		}
		if ch == '\\' && i+1 < len(input) {
			i++
			b.WriteByte(input[i])
			continue
		}
		b.WriteByte(ch)
	}
	return "", 0, fmt.Errorf("unterminated quoted string")
}

func scanPredicateNumber(input string, pos int) (string, int, error) {
	start := pos
	if input[pos] == '-' {
		pos++
		if pos >= len(input) || input[pos] < '0' || input[pos] > '9' {
			return "", 0, fmt.Errorf("invalid numeric literal near %q", input[start:])
		}
	}
	for pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
		pos++
	}
	if pos < len(input) && input[pos] == '.' {
		pos++
		if pos >= len(input) || input[pos] < '0' || input[pos] > '9' {
			return "", 0, fmt.Errorf("invalid numeric literal near %q", input[start:])
		}
		for pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
			pos++
		}
	}
	return input[start:pos], pos, nil
}

func isPredicateIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isPredicateIdentPart(ch byte) bool {
	return isPredicateIdentStart(ch) || (ch >= '0' && ch <= '9')
}
