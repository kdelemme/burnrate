package sqlguard

import (
	"strings"
	"testing"
)

func TestValidateIdentifier(t *testing.T) {
	for _, ok := range []string{"timestamp", "_ts", "http_requests", "A1", "x"} {
		if err := ValidateIdentifier(ok); err != nil {
			t.Errorf("ValidateIdentifier(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "1abc", "a-b", "a.b", "a b", "`a`", "a;", "ä", strings.Repeat("a", 129)} {
		if err := ValidateIdentifier(bad); err == nil {
			t.Errorf("ValidateIdentifier(%q) = nil, want error", bad)
		}
	}
}

func TestParseTable(t *testing.T) {
	allowed := []string{"logs", "events"}
	db, name, err := ParseTable("logs.http_requests", allowed)
	if err != nil || db != "logs" || name != "http_requests" {
		t.Fatalf("ParseTable = %q, %q, %v", db, name, err)
	}
	tests := map[string]string{
		"http_requests":        CodeInvalidIdentifier,
		"logs.http.requests":   CodeInvalidIdentifier,
		"logs.":                CodeInvalidIdentifier,
		".t":                   CodeInvalidIdentifier,
		"logs.t; DROP TABLE x": CodeInvalidIdentifier,
		"system.users":         CodeDatabaseNotAllowed,
		"slo.definitions":      CodeDatabaseNotAllowed,
		"default.t":            CodeDatabaseNotAllowed,
	}
	for in, code := range tests {
		_, _, err := ParseTable(in, allowed)
		e, ok := AsError(err)
		if !ok || e.Code != code || e.Target != TargetTable {
			t.Errorf("ParseTable(%q) = %v, want %s on table", in, err, code)
		}
	}
}

func TestIsDateTimeType(t *testing.T) {
	for typ, want := range map[string]bool{
		"DateTime": true, "DateTime('UTC')": true, "DateTime64(3)": true, "DateTime64(9, 'UTC')": true,
		"Date": false, "Date32": false, "String": false, "Nullable(DateTime)": false, "UInt32": false,
	} {
		if got := IsDateTimeType(typ); got != want {
			t.Errorf("IsDateTimeType(%q) = %v, want %v", typ, got, want)
		}
	}
}

func TestCheckLexical(t *testing.T) {
	for _, ok := range []string{
		"status < 500",
		"service = 'api'",
		"route LIKE '/v1/(%'",
		`route = 'it''s'`,
		`route = 'it\'s'`,
		"`status` < 500",
		"(status >= 200 AND status < 300) OR status = 304",
		"route = '--x' AND route != '/*'",
		"route = '#x'",
	} {
		if err := CheckLexical(ok); err != nil {
			t.Errorf("CheckLexical(%q) = %v, want nil", ok, err)
		}
	}
	tests := map[string]string{
		"route = 'a;b'":        CodeForbidden, // ';' is refused even inside strings
		"1; DROP TABLE x":      CodeForbidden,
		"status < 500 -- x":    CodeForbidden,
		"status < 500 /* x */": CodeForbidden,
		"status < 500 # x":     CodeForbidden,
		"1 = 1) OR (1":         CodeSyntax,
		"(status < 500":        CodeSyntax,
		"status < 500)":        CodeSyntax,
		"route = 'abc":         CodeSyntax,
		"`status < 500":        CodeSyntax,
	}
	for in, code := range tests {
		e, ok := AsError(CheckLexical(in))
		if !ok || e.Code != code || e.Target != TargetFragment {
			t.Errorf("CheckLexical(%q) = %v, want %s", in, e, code)
		}
	}
}

// astPrefix is EXPLAIN AST output for "SELECT count() FROM logs.http_requests
// WHERE (...)" up to the WHERE expression, as printed by ClickHouse 26.8.
const astPrefix = `SelectWithUnionQuery (children 1)
 ExpressionList (children 1)
  SelectQuery (children 3)
   ExpressionList (children 1)
    Function count (children 1)
     ExpressionList
   TablesInSelectQuery (children 1)
    TablesInSelectQueryElement (children 1)
     TableExpression (children 1)
      TableIdentifier logs.http_requests
`

func ast(where string) []string {
	return strings.Split(strings.TrimRight(astPrefix+where, "\n"), "\n")
}

func TestCheckAST(t *testing.T) {
	const table = "logs.http_requests"
	valid := ast(`   Function less (children 1)
    ExpressionList (children 2)
     Identifier status
     Literal UInt64_500
`)
	if err := CheckAST(valid, table); err != nil {
		t.Fatalf("CheckAST(valid) = %v", err)
	}
	inLiteral := ast(`   Function in (children 1)
    ExpressionList (children 2)
     Identifier status
     Literal Tuple_(UInt64_1, UInt64_2)
`)
	if err := CheckAST(inLiteral, table); err != nil {
		t.Fatalf("CheckAST(IN literal) = %v", err)
	}

	rejected := map[string][]string{
		"subquery": ast(`   Function equals (children 1)
    ExpressionList (children 2)
     Subquery (children 1)
      SelectWithUnionQuery (children 1)
       ExpressionList (children 1)
        SelectQuery (children 1)
         ExpressionList (children 1)
          Literal UInt64_1
     Literal UInt64_1
`),
		"remote": ast(`   Function equals (children 1)
    ExpressionList (children 2)
     Function remote (children 1)
      ExpressionList (children 2)
       Literal 'x'
       Literal 'y'
     Literal UInt64_1
`),
		"dictGet uppercase": ast(`   Function DICTGET (children 1)
    ExpressionList (children 1)
     Literal 'd'
`),
		"IN table": ast(`   Function in (children 1)
    ExpressionList (children 2)
     Identifier status
     Identifier logs.other
`),
		"query parameter": ast(`   Function less (children 1)
    ExpressionList (children 2)
     Identifier status
     QueryParameter x:UInt16
`),
		"extra clause": strings.Split(strings.ReplaceAll(strings.Join(ast(`   Literal UInt64_1
   ExpressionList (children 1)
    Identifier status
`), "\n"), "SelectQuery (children 3)", "SelectQuery (children 4)"), "\n"),
		"union": append(ast(`   Literal UInt64_1
`), strings.Split(`  SelectQuery (children 3)
   ExpressionList (children 1)
    Function count (children 1)
     ExpressionList
   TablesInSelectQuery (children 1)
    TablesInSelectQueryElement (children 1)
     TableExpression (children 1)
      TableIdentifier system.users
   Literal UInt64_1`, "\n")...),
		"asterisk": ast(`   Function equals (children 1)
    ExpressionList (children 2)
     Asterisk
     Literal UInt64_1
`),
	}
	for name, lines := range rejected {
		e, ok := AsError(CheckAST(lines, table))
		if !ok || e.Code != CodeForbidden {
			t.Errorf("%s: CheckAST = %v, want forbidden", name, e)
		}
	}
}
