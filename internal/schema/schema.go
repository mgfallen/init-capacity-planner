// Package schema описывает физическую схему БД и оценивает размеры таблиц/индексов.
package schema

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Profile — декларативное описание таблиц и индексов.
type Profile struct {
	Tables map[string]Table `yaml:"tables" json:"tables"`
}

// Table — таблица с оценкой строк и индексами.
type Table struct {
	Rows       int64    `yaml:"rows" json:"rows"`
	RowBytes   int64    `yaml:"row_bytes" json:"row_bytes"`
	Columns    []Column `yaml:"columns,omitempty" json:"columns,omitempty"`
	PrimaryKey []string `yaml:"primary_key,omitempty" json:"primary_key,omitempty"`
	Fillfactor int      `yaml:"fillfactor,omitempty" json:"fillfactor,omitempty"`
	Toast      bool     `yaml:"toast,omitempty" json:"toast,omitempty"`
	Indexes    []Index  `yaml:"indexes,omitempty" json:"indexes,omitempty"`
}

// Column — колонка таблицы; Type нужен только для DDL.
type Column struct {
	Name    string `yaml:"name" json:"name"`
	Type    string `yaml:"type" json:"type"`
	NotNull bool   `yaml:"not_null,omitempty" json:"not_null,omitempty"`
}

// Index — вторичный индекс; primary key учитывается отдельно.
type Index struct {
	Name       string   `yaml:"name" json:"name"`
	Columns    []string `yaml:"columns" json:"columns"`
	Unique     bool     `yaml:"unique,omitempty" json:"unique,omitempty"`
	KeyBytes   int64    `yaml:"key_bytes,omitempty" json:"key_bytes,omitempty"`
	Fillfactor int      `yaml:"fillfactor,omitempty" json:"fillfactor,omitempty"`
}

const (
	heapTupleOverhead    = 24
	linePointerBytes     = 4
	indexTupleOverhead   = 16
	defaultHeapFill      = 100
	defaultIndexFill     = 90
	defaultKeyColumnSize = 8
)

// Validate проверяет схему до расчётов и DDL.
func (p Profile) Validate() error {
	if len(p.Tables) == 0 {
		return fmt.Errorf("schema.tables must not be empty")
	}
	indexNames := map[string]string{}
	for name, t := range p.Tables {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("schema table name must not be empty")
		}
		if t.Rows < 0 {
			return fmt.Errorf("schema.tables.%s.rows must be >= 0", name)
		}
		if t.RowBytes <= 0 && t.Rows > 0 {
			return fmt.Errorf("schema.tables.%s.row_bytes must be > 0", name)
		}
		if t.Fillfactor < 0 || t.Fillfactor > 100 {
			return fmt.Errorf("schema.tables.%s.fillfactor must be in [0,100]", name)
		}
		cols := map[string]bool{}
		for _, c := range t.Columns {
			if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Type) == "" {
				return fmt.Errorf("schema.tables.%s columns need name and type", name)
			}
			if cols[c.Name] {
				return fmt.Errorf("schema.tables.%s duplicate column %q", name, c.Name)
			}
			cols[c.Name] = true
		}
		for _, pk := range t.PrimaryKey {
			if len(cols) > 0 && !cols[pk] {
				return fmt.Errorf("schema.tables.%s primary_key column %q is unknown", name, pk)
			}
		}
		for _, idx := range t.Indexes {
			if strings.TrimSpace(idx.Name) == "" || len(idx.Columns) == 0 {
				return fmt.Errorf("schema.tables.%s index needs name and columns", name)
			}
			if prev, ok := indexNames[idx.Name]; ok {
				return fmt.Errorf("schema index %q is used by %s and %s", idx.Name, prev, name)
			}
			indexNames[idx.Name] = name
			if idx.KeyBytes < 0 {
				return fmt.Errorf("schema.tables.%s.indexes.%s.key_bytes must be >= 0", name, idx.Name)
			}
			if idx.Fillfactor < 0 || idx.Fillfactor > 100 {
				return fmt.Errorf("schema.tables.%s.indexes.%s.fillfactor must be in [0,100]", name, idx.Name)
			}
			if len(cols) > 0 {
				for _, c := range idx.Columns {
					if !cols[c] {
						return fmt.Errorf("schema.tables.%s.indexes.%s column %q is unknown", name, idx.Name, c)
					}
				}
			}
		}
	}
	return nil
}

// Hash возвращает канонический SHA-256 схемы.
func (p Profile) Hash() string {
	b, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TableCount возвращает число таблиц.
func (p Profile) TableCount() int { return len(p.Tables) }

// IndexCount считает primary-key и вторичные индексы.
func (p Profile) IndexCount() int {
	n := 0
	for _, t := range p.Tables {
		if len(t.PrimaryKey) > 0 {
			n++
		}
		n += len(t.Indexes)
	}
	return n
}

// AverageRowBytes возвращает средний row_bytes по строкам всех таблиц.
func (p Profile) AverageRowBytes() int64 {
	var rows, bytes int64
	for _, t := range p.Tables {
		rows += t.Rows
		bytes += t.Rows * t.RowBytes
	}
	if rows == 0 {
		return 0
	}
	return bytes / rows
}

// TotalDataGB оценивает heap + индексы с учётом bloat.
func (p Profile) TotalDataGB(bloat float64) float64 {
	if bloat <= 0 {
		bloat = 1
	}
	var bytes float64
	for _, t := range p.Tables {
		fill := t.Fillfactor
		if fill <= 0 {
			fill = defaultHeapFill
		}
		rowBytes := t.RowBytes + heapTupleOverhead + linePointerBytes
		heap := float64(t.Rows) * float64(rowBytes) / (float64(fill) / 100)
		bytes += heap * bloat
		if len(t.PrimaryKey) > 0 {
			bytes += float64(t.Rows) * float64(indexKeyBytes(t.PrimaryKey, 0)+indexTupleOverhead) /
				(float64(defaultIndexFill) / 100) * bloat
		}
		for _, idx := range t.Indexes {
			f := idx.Fillfactor
			if f <= 0 {
				f = defaultIndexFill
			}
			key := indexKeyBytes(idx.Columns, idx.KeyBytes)
			bytes += float64(t.Rows) * float64(key+indexTupleOverhead) /
				(float64(f) / 100) * bloat
		}
	}
	return bytes / (1024 * 1024 * 1024)
}

// DDL возвращает детерминированные CREATE TABLE/INDEX statements.
func (p Profile) DDL() ([]string, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	var out []string
	for _, name := range sortedTables(p.Tables) {
		t := p.Tables[name]
		if len(t.Columns) == 0 {
			return nil, fmt.Errorf("schema.tables.%s needs columns for DDL", name)
		}
		cols := make([]string, 0, len(t.Columns)+1)
		for _, c := range t.Columns {
			s := quoteIdent(c.Name) + " " + c.Type
			if c.NotNull {
				s += " NOT NULL"
			}
			cols = append(cols, s)
		}
		if len(t.PrimaryKey) > 0 {
			cols = append(cols, "PRIMARY KEY ("+quoteList(t.PrimaryKey)+")")
		}
		stmt := "CREATE TABLE " + quoteIdent(name) + " (" + strings.Join(cols, ", ") + ")"
		if t.Fillfactor > 0 {
			stmt += fmt.Sprintf(" WITH (fillfactor=%d)", t.Fillfactor)
		}
		out = append(out, stmt)

		for _, idx := range sortedIndexes(t.Indexes) {
			kind := "INDEX"
			if idx.Unique {
				kind = "UNIQUE INDEX"
			}
			stmt := "CREATE " + kind + " " + quoteIdent(idx.Name) +
				" ON " + quoteIdent(name) + " (" + quoteList(idx.Columns) + ")"
			if idx.Fillfactor > 0 {
				stmt += fmt.Sprintf(" WITH (fillfactor=%d)", idx.Fillfactor)
			}
			out = append(out, stmt)
		}
	}
	return out, nil
}

// InsertSQL генерирует детерминированные INSERT для smoke-загрузки схемы.
func (p Profile) InsertSQL(seed int64, maxRows int) ([]string, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if maxRows <= 0 {
		maxRows = 100
	}
	var out []string
	for _, name := range sortedTables(p.Tables) {
		t := p.Tables[name]
		if len(t.Columns) == 0 {
			continue
		}
		n := int(t.Rows)
		if n > maxRows {
			n = maxRows
		}
		rows := make([]string, 0, n)
		for i := 0; i < n; i++ {
			vals := make([]string, 0, len(t.Columns))
			for j, c := range t.Columns {
				vals = append(vals, literal(c, seed+int64(i*len(t.Columns)+j)))
			}
			rows = append(rows, "("+strings.Join(vals, ", ")+")")
		}
		if len(rows) > 0 {
			cols := make([]string, 0, len(t.Columns))
			for _, c := range t.Columns {
				cols = append(cols, quoteIdent(c.Name))
			}
			out = append(out, "INSERT INTO "+quoteIdent(name)+" ("+strings.Join(cols, ", ")+") VALUES "+strings.Join(rows, ", "))
		}
	}
	return out, nil
}

func indexKeyBytes(cols []string, explicit int64) int64 {
	if explicit > 0 {
		return explicit
	}
	if len(cols) == 0 {
		return defaultKeyColumnSize
	}
	return int64(defaultKeyColumnSize * len(cols))
}

func sortedTables(tables map[string]Table) []string {
	out := make([]string, 0, len(tables))
	for name := range tables {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func sortedIndexes(indexes []Index) []Index {
	out := append([]Index(nil), indexes...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func quoteList(cols []string) string {
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		out = append(out, quoteIdent(c))
	}
	return strings.Join(out, ", ")
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func literal(c Column, n int64) string {
	t := strings.ToLower(c.Type)
	switch {
	case strings.Contains(t, "int"), strings.Contains(t, "serial"):
		return strconv.FormatInt(n+1, 10)
	case strings.Contains(t, "bool"):
		return "true"
	case strings.Contains(t, "timestamp"), strings.Contains(t, "date"):
		return "'2026-01-01T00:00:00Z'"
	default:
		return "'" + strings.ReplaceAll(fmt.Sprintf("v_%d", n), "'", "''") + "'"
	}
}
