package postgresstate

// Recognition of one *known* historical state: the exact canonical v1
// PostgreSQL baseline with its migration registry absent. Expectations are
// derived from migrations[0], not maintained as a second schema catalogue.
// No guessed legacy column mappings or silent renaming is performed.

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"nelvi/internal/pgclient"
)

var legacyTableDDL = regexp.MustCompile(`(?i)^CREATE TABLE IF NOT EXISTS (nelvi_[a-z0-9_]+)\s*\((.*)\)$`)
var legacyIndexDDL = regexp.MustCompile(`(?i)^CREATE INDEX IF NOT EXISTS ([a-z0-9_]+) ON (nelvi_[a-z0-9_]+)\s*\((.*)\)$`)
var legacyColumnDDL = regexp.MustCompile(`(?i)^([a-z_][a-z0-9_]*)\s+(smallint|integer|bigint|text|boolean|jsonb|timestamptz)\b(.*)$`)

type baselineColumn struct{ name, kind, nullable, hasDefault string }
type baselineTable struct {
	columns []baselineColumn
	indexes map[string]string
}

// Delimit commas within declarations without splitting CHECK(), PRIMARY KEY()
// or DEFAULT string literals. Only the canonical v1 SQL grammar is recognized.
func splitDDL(text string) ([]string, error) {
	var out []string
	depth := 0
	quote := false
	start := 0
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\'':
			if quote && i+1 < len(text) && text[i+1] == '\'' {
				i++
				continue
			}
			quote = !quote
		case '(':
			if !quote {
				depth++
			}
		case ')':
			if !quote {
				depth--
				if depth < 0 {
					return nil, fmt.Errorf("unbalanced baseline definition")
				}
			}
		case ',':
			if !quote && depth == 0 {
				out = append(out, strings.TrimSpace(text[start:i]))
				start = i + 1
			}
		}
	}
	if quote || depth != 0 {
		return nil, fmt.Errorf("unbalanced baseline definition")
	}
	return append(out, strings.TrimSpace(text[start:])), nil
}
func canonicalIndexColumns(raw string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer(" ", "", "\t", "", "\n", "").Replace(raw)), ""))
}
func expectedBaseline() (map[string]*baselineTable, error) {
	out := map[string]*baselineTable{}
	for _, sql := range migrations[0].statements {
		if match := legacyTableDDL.FindStringSubmatch(sql); match != nil {
			name := match[1]
			if out[name] != nil {
				return nil, fmt.Errorf("duplicate canonical table %s", name)
			}
			parts, err := splitDDL(match[2])
			if err != nil {
				return nil, err
			}
			def := &baselineTable{indexes: map[string]string{}}
			compositePK := map[string]bool{}
			for _, part := range parts {
				if strings.HasPrefix(part, "PRIMARY KEY(") && strings.HasSuffix(part, ")") {
					for _, name := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(part, "PRIMARY KEY("), ")"), ",") {
						compositePK[strings.TrimSpace(name)] = true
					}
				}
			}
			for _, part := range parts {
				m := legacyColumnDDL.FindStringSubmatch(part)
				if m == nil {
					if strings.HasPrefix(part, "PRIMARY KEY(") {
						continue
					}
					return nil, fmt.Errorf("unsupported canonical baseline definition %s", part)
				}
				null := "YES"
				tail := strings.ToUpper(m[3])
				if strings.Contains(tail, "NOT NULL") || strings.Contains(tail, "PRIMARY KEY") || compositePK[m[1]] {
					null = "NO"
				}
				defaultState := "none"
				if strings.Contains(tail, "DEFAULT ") {
					defaultState = "present"
				}
				def.columns = append(def.columns, baselineColumn{m[1], m[2], null, defaultState})
				if strings.Contains(tail, "UNIQUE") {
					def.indexes[name+"_"+m[1]+"_key"] = "unique:" + m[1]
				}
			}
			def.indexes[name+"_pkey"] = "unique:"
			pk := []string{}
			for _, col := range def.columns {
				if compositePK[col.name] {
					pk = append(pk, col.name)
				}
			}
			if len(pk) == 0 {
				for _, part := range parts {
					if strings.Contains(part, "PRIMARY KEY") && !strings.HasPrefix(part, "PRIMARY KEY(") {
						pk = append(pk, strings.Fields(part)[0])
					}
				}
			}
			def.indexes[name+"_pkey"] = "unique:" + strings.Join(pk, ",")
			out[name] = def
		} else if match := legacyIndexDDL.FindStringSubmatch(sql); match != nil {
			table := out[match[2]]
			if table == nil {
				return nil, fmt.Errorf("canonical index on absent table")
			}
			table.indexes[match[1]] = "plain:" + canonicalIndexColumns(match[3])
		} else {
			return nil, fmt.Errorf("unknown baseline migration SQL")
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty canonical baseline")
	}
	return out, nil
}

func registryPresent(ctx context.Context, pool stateQueryer) (bool, error) {
	row, err := pool.Query(ctx, `SELECT (to_regclass('public.nelvi_schema_migrations') IS NOT NULL)::text`)
	if err != nil {
		return false, err
	}
	if row.Rows() != 1 {
		return false, fmt.Errorf("cannot identify PostgreSQL migration registry")
	}
	value, _ := row.String(0, 0)
	return value == "true" || value == "t", nil
}

// classifyLegacyBaseline is a read-only structural comparison. Unknown or
// partially matching databases fail closed; a truly empty Nelvi schema is a
// fresh installation, not a legacy conversion.
func classifyLegacyBaseline(ctx context.Context, pool stateQueryer) (bool, error) {
	expected, err := expectedBaseline()
	if err != nil {
		return false, err
	}
	tables, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE' AND table_name LIKE 'nelvi_%' ORDER BY table_name`)
	if err != nil {
		return false, err
	}
	if tables.Rows() == 0 {
		// An unrelated/unknown legacy format must not be silently treated as
		// a brand-new Nelvi database and initialized alongside old tables.
		all, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'`)
		if err != nil {
			return false, err
		}
		if all.Rows() > 0 {
			return false, fmt.Errorf("unknown pre-Nelvi PostgreSQL tables without canonical migration registry")
		}
		return false, nil
	}
	if tables.Rows() != len(expected) {
		return false, fmt.Errorf("unknown Nelvi database schema without migration registry: table set differs from canonical v1 baseline")
	}
	found := map[string]bool{}
	for i := 0; i < tables.Rows(); i++ {
		name, _ := tables.String(i, 0)
		if expected[name] == nil || found[name] {
			return false, fmt.Errorf("unknown Nelvi legacy table %q", name)
		}
		found[name] = true
	}
	columns, err := pool.Query(ctx, `SELECT table_name,column_name,udt_name,is_nullable,(column_default IS NOT NULL)::text FROM information_schema.columns WHERE table_schema='public' AND table_name LIKE 'nelvi_%' ORDER BY table_name,ordinal_position`)
	if err != nil {
		return false, err
	}
	observed := map[string][]baselineColumn{}
	for i := 0; i < columns.Rows(); i++ {
		table, _ := columns.String(i, 0)
		name, _ := columns.String(i, 1)
		kind, _ := columns.String(i, 2)
		nullable, _ := columns.String(i, 3)
		hasDefault, _ := columns.String(i, 4)
		d := "none"
		if hasDefault == "true" || hasDefault == "t" {
			d = "present"
		}
		observed[table] = append(observed[table], baselineColumn{name, kind, nullable, d})
	}
	for table, def := range expected {
		got := observed[table]
		if len(got) != len(def.columns) {
			return false, fmt.Errorf("legacy %s column count differs from canonical v1", table)
		}
		for i, col := range def.columns {
			if got[i] != col {
				return false, fmt.Errorf("legacy %s column %d differs from canonical v1", table, i+1)
			}
		}
	}
	indexes, err := pool.Query(ctx, `SELECT tablename,indexname,indexdef FROM pg_indexes WHERE schemaname='public' AND tablename LIKE 'nelvi_%' ORDER BY tablename,indexname`)
	if err != nil {
		return false, err
	}
	indexCount := map[string]int{}
	for i := 0; i < indexes.Rows(); i++ {
		table, _ := indexes.String(i, 0)
		name, _ := indexes.String(i, 1)
		definition, _ := indexes.String(i, 2)
		def := expected[table]
		if def == nil {
			return false, fmt.Errorf("unexpected Nelvi index table %s", table)
		}
		signature, ok := def.indexes[name]
		if !ok {
			return false, fmt.Errorf("unexpected Nelvi v1 index %s", name)
		}
		start := strings.Index(definition, "(")
		end := strings.LastIndex(definition, ")")
		if start < 0 || end <= start {
			return false, fmt.Errorf("uninspectable index %s", name)
		}
		actual := canonicalIndexColumns(definition[start+1 : end])
		parts := strings.SplitN(signature, ":", 2)
		isUnique := strings.Contains(strings.ToUpper(definition), "CREATE UNIQUE INDEX")
		if (parts[0] == "unique") != isUnique || actual != parts[1] {
			return false, fmt.Errorf("legacy v1 index definition mismatch: %s", name)
		}
		indexCount[table]++
	}
	for table, def := range expected {
		if indexCount[table] != len(def.indexes) {
			return false, fmt.Errorf("legacy %s index count differs from canonical v1", table)
		}
	}
	// Named indexes alone cannot prove a primary key or unique constraint.
	// Require their canonical constraint types and reject hidden foreign keys.
	expectedConstraints := map[string]string{}
	for table, def := range expected {
		expectedConstraints[table+"_pkey"] = "p"
		for name := range def.indexes {
			if strings.HasSuffix(name, "_key") {
				expectedConstraints[name] = "u"
			}
		}
	}
	expectedConstraints["nelvi_state_id_check"] = "c"
	constraints, err := pool.Query(ctx, `SELECT t.relname,c.conname,c.contype::text FROM pg_constraint c JOIN pg_class t ON t.oid=c.conrelid JOIN pg_namespace n ON n.oid=t.relnamespace WHERE n.nspname='public' AND t.relname LIKE 'nelvi_%' AND c.contype IN ('p','u','f','c') ORDER BY c.conname`)
	if err != nil {
		return false, err
	}
	if constraints.Rows() != len(expectedConstraints) {
		return false, fmt.Errorf("legacy baseline constraint count differs")
	}
	for i := 0; i < constraints.Rows(); i++ {
		name, _ := constraints.String(i, 1)
		typ, _ := constraints.String(i, 2)
		if expectedConstraints[name] != typ {
			return false, fmt.Errorf("legacy baseline constraint mismatch: %s", name)
		}
	}
	validity, err := pool.Query(ctx, `SELECT t.relname,ix.relname,i.indisvalid::text,i.indisready::text FROM pg_index i JOIN pg_class t ON t.oid=i.indrelid JOIN pg_class ix ON ix.oid=i.indexrelid JOIN pg_namespace n ON n.oid=t.relnamespace WHERE n.nspname='public' AND t.relname LIKE 'nelvi_%'`)
	if err != nil {
		return false, err
	}
	if validity.Rows() != indexes.Rows() {
		return false, fmt.Errorf("legacy v1 index catalogue mismatch")
	}
	for i := 0; i < validity.Rows(); i++ {
		valid, _ := validity.String(i, 2)
		ready, _ := validity.String(i, 3)
		if (valid != "t" && valid != "true") || (ready != "t" && ready != "true") {
			return false, fmt.Errorf("legacy baseline contains an invalid or unfinished index")
		}
	}
	checks, err := pool.Query(ctx, `SELECT pg_get_constraintdef(c.oid) FROM pg_constraint c JOIN pg_class t ON t.oid=c.conrelid JOIN pg_namespace n ON n.oid=t.relnamespace WHERE n.nspname='public' AND t.relname='nelvi_state' AND c.contype='c'`)
	if err != nil {
		return false, err
	}
	if checks.Rows() != 1 {
		return false, fmt.Errorf("legacy state CHECK constraint mismatch")
	}
	check, _ := checks.String(0, 0)
	compact := strings.NewReplacer(" ", "", "(", "", ")", "", "::smallint", "").Replace(strings.ToLower(check))
	if !strings.Contains(compact, "id=1") {
		return false, fmt.Errorf("legacy state key constraint differs")
	}
	return true, nil
}

// Keep the recovery of the missing registry transactional. Only the canonical
// migration runner is allowed to apply v2+; v1 is *marked*, never rerun or
// silently reconstructed for an ambiguous database.
func bootstrapBaselineRegistry(ctx context.Context, pool *pgclient.Conn) error {
	return pool.Tx(ctx, func(conn *pgclient.Conn) error {
		if err := conn.Exec(ctx, `CREATE TABLE nelvi_schema_migrations (version integer PRIMARY KEY, name text NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			return err
		}
		return conn.Exec(ctx, `INSERT INTO nelvi_schema_migrations(version,name) VALUES($1,$2)`, 1, baselineMigrationName)
	})
}

func baselineTablesForTest() []string {
	v, _ := expectedBaseline()
	names := make([]string, 0, len(v))
	for n := range v {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
