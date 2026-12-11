// Package sqlguard validates the untrusted parts of SLO indicators before they
// are spliced into ClickHouse queries: source identifiers (allowlisted
// database, existing table, DateTime timestamp column) and boolean SQL
// fragments (filter, good, total).
//
// Fragments are checked in layers: a lexical scan (no ';', no comments,
// balanced parentheses), ClickHouse's own parser via EXPLAIN AST (exactly one
// SELECT over the source table, no subqueries, table references or denylisted
// functions, only allowlisted AST node types), and an analysis probe
// (SELECT countIf(<expr>) ... WHERE 0) that resolves columns and checks the
// expression is boolean. Every query runs as the readonly slo_reader, whose
// settings profile bounds execution time and rows read.
package sqlguard

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Target says which part of an indicator an Error is about.
type Target int

// Error targets.
const (
	// TargetTable: indicator.source.table.
	TargetTable Target = iota + 1
	// TargetTimestamp: indicator.source.timestampField.
	TargetTimestamp
	// TargetFragment: the SQL fragment being validated.
	TargetFragment
)

// Error codes.
const (
	CodeInvalidIdentifier  = "invalid_identifier"
	CodeDatabaseNotAllowed = "database_not_allowed"
	CodeTableNotFound      = "table_not_found"
	CodeColumnNotFound     = "column_not_found"
	CodeInvalidType        = "invalid_type"
	CodeEmpty              = "required"
	CodeForbidden          = "forbidden"
	CodeSyntax             = "syntax_error"
	CodeInvalidExpression  = "invalid_expression"
)

// Error is a validation failure caused by user input. Errors of any other
// type returned by this package are infrastructure failures (ClickHouse
// unreachable, timeouts) and must not be reported as user errors.
type Error struct {
	Target  Target
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func userErr(target Target, code, format string, args ...any) *Error {
	return &Error{Target: target, Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsError returns the *Error in err's chain, if any.
func AsError(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// maxIdentifierLength bounds a single identifier part.
const maxIdentifierLength = 128

// ValidateIdentifier checks one identifier part (database, table or column
// name): ^[A-Za-z_][A-Za-z0-9_]*$.
func ValidateIdentifier(s string) error {
	if len(s) > maxIdentifierLength || !identRe.MatchString(s) {
		return fmt.Errorf("invalid identifier %q: use letters, digits and underscores, not starting with a digit", s)
	}
	return nil
}

// ParseTable splits db.table, validates both parts and checks db against the
// allowlist.
func ParseTable(table string, allowedDBs []string) (db, name string, err error) {
	db, name, ok := strings.Cut(table, ".")
	if !ok || strings.Contains(name, ".") {
		return "", "", userErr(TargetTable, CodeInvalidIdentifier, "table must be written as database.table, got %q", table)
	}
	if err := ValidateIdentifier(db); err != nil {
		return "", "", userErr(TargetTable, CodeInvalidIdentifier, "%v", err)
	}
	if err := ValidateIdentifier(name); err != nil {
		return "", "", userErr(TargetTable, CodeInvalidIdentifier, "%v", err)
	}
	if !slices.Contains(allowedDBs, db) {
		return "", "", userErr(TargetTable, CodeDatabaseNotAllowed,
			"database %q is not an allowed source database (allowed: %s)", db, strings.Join(allowedDBs, ", "))
	}
	return db, name, nil
}

// QuoteIdentifier backquotes an identifier part that passed ValidateIdentifier.
func QuoteIdentifier(s string) string { return "`" + s + "`" }

// QuoteTable backquotes both parts of a validated db.table.
func QuoteTable(db, name string) string { return QuoteIdentifier(db) + "." + QuoteIdentifier(name) }

// Guard runs the checks that need ClickHouse, as the readonly reader user.
type Guard struct {
	reader     driver.Conn
	allowedDBs []string
}

// New returns a Guard using the reader connection and the source-database
// allowlist (config SLO_SOURCE_DATABASES).
func New(reader driver.Conn, allowedDBs []string) *Guard {
	return &Guard{reader: reader, allowedDBs: slices.Clone(allowedDBs)}
}

// AllowedDatabases returns the source-database allowlist.
func (g *Guard) AllowedDatabases() []string { return slices.Clone(g.allowedDBs) }

// Table validates table against the allowlist and returns its quoted form,
// ready to splice into SQL.
func (g *Guard) Table(table string) (string, error) {
	db, name, err := ParseTable(table, g.allowedDBs)
	if err != nil {
		return "", err
	}
	return QuoteTable(db, name), nil
}

// CheckSource confirms that table is an allowlisted db.table that exists and
// that tsField is one of its DateTime or DateTime64 columns.
func (g *Guard) CheckSource(ctx context.Context, table, tsField string) error {
	db, name, err := ParseTable(table, g.allowedDBs)
	if err != nil {
		return err
	}
	if err := ValidateIdentifier(tsField); err != nil {
		return userErr(TargetTimestamp, CodeInvalidIdentifier, "%v", err)
	}

	ctx = clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters{"db": db, "table": name}))
	rows, err := g.reader.Query(ctx,
		"SELECT name, type FROM system.columns WHERE database = {db:String} AND table = {table:String}")
	if err != nil {
		return fmt.Errorf("sqlguard: read columns of %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	found, colType := false, ""
	n := 0
	for rows.Next() {
		var col, typ string
		if err := rows.Scan(&col, &typ); err != nil {
			return fmt.Errorf("sqlguard: scan columns of %s: %w", table, err)
		}
		n++
		if col == tsField {
			found, colType = true, typ
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlguard: read columns of %s: %w", table, err)
	}
	switch {
	case n == 0:
		return userErr(TargetTable, CodeTableNotFound, "table %s does not exist or is not readable", table)
	case !found:
		return userErr(TargetTimestamp, CodeColumnNotFound, "column %q does not exist in %s", tsField, table)
	case !IsDateTimeType(colType):
		return userErr(TargetTimestamp, CodeInvalidType, "column %q has type %s, want DateTime or DateTime64", tsField, colType)
	}
	return nil
}

// IsDateTimeType reports whether a ClickHouse column type is DateTime or
// DateTime64 (with or without precision and timezone).
func IsDateTimeType(t string) bool {
	return t == "DateTime" || strings.HasPrefix(t, "DateTime(") || strings.HasPrefix(t, "DateTime64(")
}

// ValidateFragment checks a boolean SQL fragment against table. It returns
// an *Error for bad input; any other error is an infrastructure failure.
func (g *Guard) ValidateFragment(ctx context.Context, table, expr string) error {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return userErr(TargetFragment, CodeEmpty, "expression is required")
	}
	if err := CheckLexical(expr); err != nil {
		return err
	}
	db, name, err := ParseTable(table, g.allowedDBs)
	if err != nil {
		return err
	}
	quoted := QuoteTable(db, name)

	ast, err := g.explainAST(ctx, "EXPLAIN AST SELECT count() FROM "+quoted+" WHERE ("+expr+")")
	if err != nil {
		return err
	}
	if err := CheckAST(ast, db+"."+name); err != nil {
		return err
	}

	// Analysis probe: resolves identifiers and types without reading rows.
	// countIf requires a boolean (UInt8) argument, which is what WHERE and
	// countIf receive in the preview and rollup queries.
	var n uint64
	probe := "SELECT countIf(" + expr + ") FROM " + quoted + " WHERE 0"
	if err := g.reader.QueryRow(ctx, probe).Scan(&n); err != nil {
		if msg, ok := exceptionMessage(err); ok {
			return userErr(TargetFragment, CodeInvalidExpression, "%s", msg)
		}
		return fmt.Errorf("sqlguard: probe fragment: %w", err)
	}
	return nil
}

func (g *Guard) explainAST(ctx context.Context, query string) ([]string, error) {
	rows, err := g.reader.Query(ctx, query)
	if err != nil {
		if msg, ok := exceptionMessage(err); ok {
			return nil, userErr(TargetFragment, CodeSyntax, "%s", msg)
		}
		return nil, fmt.Errorf("sqlguard: explain fragment: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, fmt.Errorf("sqlguard: scan explain: %w", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		if msg, ok := exceptionMessage(err); ok {
			return nil, userErr(TargetFragment, CodeSyntax, "%s", msg)
		}
		return nil, fmt.Errorf("sqlguard: explain fragment: %w", err)
	}
	return lines, nil
}

// maxMessageLength truncates ClickHouse error messages returned to users.
const maxMessageLength = 500

// exceptionMessage extracts a server exception's message. Server exceptions
// mean ClickHouse rejected the query text; anything else is infrastructure.
func exceptionMessage(err error) (string, bool) {
	var ex *clickhouse.Exception
	if !errors.As(err, &ex) {
		return "", false
	}
	msg := strings.TrimSpace(ex.Message)
	if len(msg) > maxMessageLength {
		msg = msg[:maxMessageLength] + "…"
	}
	return fmt.Sprintf("%s (ClickHouse error %d)", msg, ex.Code), true
}

// CheckLexical rejects fragments that try to break out of the surrounding
// parentheses or hide text from the parser: any ';', comments, unbalanced
// parentheses and unterminated quotes.
func CheckLexical(expr string) error {
	if strings.Contains(expr, ";") {
		return userErr(TargetFragment, CodeForbidden, "';' is not allowed")
	}
	depth := 0
	for i := 0; i < len(expr); i++ {
		c := expr[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			end, ok := skipQuoted(expr, i)
			if !ok {
				return userErr(TargetFragment, CodeSyntax, "unterminated quote starting at position %d", i+1)
			}
			i = end
		case c == '-' && i+1 < len(expr) && expr[i+1] == '-',
			c == '/' && i+1 < len(expr) && expr[i+1] == '*',
			c == '#':
			return userErr(TargetFragment, CodeForbidden, "comments are not allowed")
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth < 0 {
				return userErr(TargetFragment, CodeSyntax, "unbalanced parentheses: unexpected ')' at position %d", i+1)
			}
		}
	}
	if depth != 0 {
		return userErr(TargetFragment, CodeSyntax, "unbalanced parentheses: missing ')'")
	}
	return nil
}

// skipQuoted returns the index of the closing quote of the quoted run that
// starts at i. Backslash escapes and doubled quotes are both supported.
func skipQuoted(s string, i int) (int, bool) {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case q:
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j, true
		}
	}
	return 0, false
}

// astNode is one line of EXPLAIN AST output.
type astNode struct {
	kind     string // e.g. "Function", "Identifier", "Subquery"
	arg      string // e.g. function name, identifier, literal
	children []*astNode
	declared int // "(children N)", -1 when absent
}

// parseAST rebuilds the tree from EXPLAIN AST lines (one space of
// indentation per level).
func parseAST(lines []string) (*astNode, error) {
	root := &astNode{kind: "root", declared: -1}
	stack := []*astNode{root}
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		depth := len(line) - len(strings.TrimLeft(line, " "))
		n := parseASTLine(strings.TrimLeft(line, " "))
		if depth+1 > len(stack) {
			return nil, fmt.Errorf("unexpected indentation in AST line %q", line)
		}
		stack = stack[:depth+1]
		parent := stack[depth]
		parent.children = append(parent.children, n)
		stack = append(stack, n)
	}
	return root, nil
}

var childrenRe = regexp.MustCompile(`\(children (\d+)\)$`)

func parseASTLine(s string) *astNode {
	n := &astNode{declared: -1}
	if m := childrenRe.FindStringSubmatchIndex(s); m != nil {
		n.declared, _ = strconv.Atoi(s[m[2]:m[3]])
		s = strings.TrimSpace(s[:m[0]])
	}
	n.kind, n.arg, _ = strings.Cut(s, " ")
	// Function names may be followed by "(alias x)".
	if n.kind == "Function" {
		n.arg, _, _ = strings.Cut(n.arg, " ")
	}
	return n
}

// allowedNodeKinds are the AST node types a plain boolean expression over one
// table produces. Anything else (Subquery, QueryParameter, Asterisk,
// window definitions, ...) is rejected.
var allowedNodeKinds = map[string]bool{
	"SelectWithUnionQuery":       true,
	"SelectQuery":                true,
	"ExpressionList":             true,
	"TablesInSelectQuery":        true,
	"TablesInSelectQueryElement": true,
	"TableExpression":            true,
	"TableIdentifier":            true,
	"Function":                   true,
	"Identifier":                 true,
	"Literal":                    true,
	"DataType":                   true,
}

// deniedFunctions read outside the source table or have side effects.
// Matched case-insensitively; entries ending in '*' are prefixes.
var deniedFunctions = []string{
	"file", "url", "urlcluster", "input", "remote*", "cluster*", "s3*", "gcs*", "oss*",
	"azureblobstorage*", "hdfs*", "mysql*", "postgresql*", "mongodb*", "redis*", "sqlite*",
	"jdbc*", "odbc*", "executable*", "iceberg*", "deltalake*", "hudi*", "dict*", "joinget*",
	"sleep*", "view", "merge", "loop", "numbers*", "zeros*", "generaterandom*", "values",
	"null", "fuzzjson", "fuzzquery", "catboostevaluate", "naivebayesclassifier",
	"evalmlmethod", "modelevaluate",
}

// inFunctions take a set as their second argument, which may name a table.
var inFunctions = map[string]bool{
	"in": true, "notin": true, "globalin": true, "globalnotin": true,
	"nullin": true, "notnullin": true, "globalnullin": true, "globalnotnullin": true,
}

func isDeniedFunction(name string) bool {
	l := strings.ToLower(name)
	for _, d := range deniedFunctions {
		if p, ok := strings.CutSuffix(d, "*"); ok {
			if strings.HasPrefix(l, p) {
				return true
			}
		} else if l == d {
			return true
		}
	}
	return false
}

// CheckAST validates the EXPLAIN AST output of
// "SELECT count() FROM <table> WHERE (<expr>)": exactly one SELECT, reading
// only table (db.name, unquoted), with exactly the select list, FROM and
// WHERE clauses, and an expression built from allowed node kinds and
// functions.
func CheckAST(lines []string, table string) error {
	root, err := parseAST(lines)
	if err != nil {
		return userErr(TargetFragment, CodeSyntax, "%v", err)
	}
	forbidden := func(format string, args ...any) error {
		return userErr(TargetFragment, CodeForbidden, format, args...)
	}

	counts := map[string]int{}
	var walkErr error
	var walk func(n *astNode)
	walk = func(n *astNode) {
		if walkErr != nil {
			return
		}
		counts[n.kind]++
		switch {
		case n.kind == "Subquery":
			walkErr = forbidden("subqueries are not allowed")
		case n.kind == "QueryParameter":
			walkErr = forbidden("query parameters are not allowed")
		case !allowedNodeKinds[n.kind]:
			walkErr = forbidden("unsupported expression element %s", n.kind)
		case n.kind == "TableIdentifier" && n.arg != table:
			walkErr = forbidden("references to other tables are not allowed (%s)", n.arg)
		case n.kind == "Function" && isDeniedFunction(n.arg):
			walkErr = forbidden("function %s is not allowed", n.arg)
		case n.kind == "Function" && inFunctions[strings.ToLower(n.arg)] && inReadsTable(n):
			walkErr = forbidden("IN with a table or set name is not allowed; use a literal list or has()")
		}
		for _, c := range n.children {
			walk(c)
		}
	}
	for _, c := range root.children {
		walk(c)
	}
	if walkErr != nil {
		return walkErr
	}

	switch {
	case len(root.children) != 1 || root.children[0].kind != "SelectWithUnionQuery":
		return forbidden("the expression must be a single boolean expression")
	case counts["SelectWithUnionQuery"] != 1, counts["SelectQuery"] != 1:
		return forbidden("UNION and nested queries are not allowed")
	case counts["TableExpression"] != 1, counts["TableIdentifier"] != 1:
		return forbidden("references to other tables are not allowed")
	}
	sel := findKind(root, "SelectQuery")
	if sel == nil || len(sel.children) != 3 {
		return forbidden("the expression must not add clauses (GROUP BY, ORDER BY, LIMIT, SETTINGS, ...)")
	}
	return nil
}

// inReadsTable reports whether an IN-family function's set argument is an
// identifier (a table or a named set) rather than a literal or expression.
func inReadsTable(fn *astNode) bool {
	if len(fn.children) != 1 || fn.children[0].kind != "ExpressionList" {
		return true
	}
	args := fn.children[0].children
	return len(args) != 2 || args[1].kind == "Identifier" || args[1].kind == "TableIdentifier"
}

func findKind(n *astNode, kind string) *astNode {
	if n.kind == kind {
		return n
	}
	for _, c := range n.children {
		if f := findKind(c, kind); f != nil {
			return f
		}
	}
	return nil
}
