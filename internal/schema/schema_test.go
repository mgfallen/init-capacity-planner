package schema

import (
	"strings"
	"testing"
)

func TestProfile_TableAndIndexCounts(t *testing.T) {
	t.Parallel()

	p := tpccLikeProfile()
	if got, want := p.TableCount(), 9; got != want {
		t.Fatalf("tables = %d, want %d", got, want)
	}
	if got, want := p.IndexCount(), 10; got != want {
		t.Fatalf("indexes = %d, want %d", got, want)
	}
}

func TestProfile_Validate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		edit    func(*Profile)
		wantErr string
	}{
		{name: "valid", edit: func(*Profile) {}},
		{
			name: "unknown index column",
			edit: func(p *Profile) {
				t := p.Tables["oorder"]
				t.Indexes[0].Columns = []string{"missing"}
				p.Tables["oorder"] = t
			},
			wantErr: "is unknown",
		},
		{
			name: "duplicate index",
			edit: func(p *Profile) {
				t := p.Tables["oorder"]
				t.Indexes = append(t.Indexes, t.Indexes[0])
				p.Tables["oorder"] = t
			},
			wantErr: "is used by",
		},
		{
			name: "bad fillfactor",
			edit: func(p *Profile) {
				t := p.Tables["oorder"]
				t.Fillfactor = 101
				p.Tables["oorder"] = t
			},
			wantErr: "fillfactor",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tpccLikeProfile()
			tc.edit(&p)
			err := p.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestProfile_DDLAndInsertSQL(t *testing.T) {
	t.Parallel()

	p := tpccLikeProfile()
	ddl, err := p.DDL()
	if err != nil {
		t.Fatalf("DDL: %v", err)
	}
	if len(ddl) != 9+2 {
		t.Fatalf("DDL statements = %d, want 11", len(ddl))
	}
	if !strings.HasPrefix(ddl[0], `CREATE TABLE "customer"`) {
		t.Fatalf("first DDL = %q", ddl[0])
	}
	insert, err := p.InsertSQL(1, 5)
	if err != nil {
		t.Fatalf("InsertSQL: %v", err)
	}
	if len(insert) != 9 {
		t.Fatalf("insert statements = %d, want 9", len(insert))
	}
	if !strings.Contains(insert[0], "VALUES") {
		t.Fatalf("insert = %q", insert[0])
	}
}

func TestProfile_TotalDataGrowsWithRows(t *testing.T) {
	t.Parallel()

	p := Profile{Tables: map[string]Table{
		"t": {Rows: 100, RowBytes: 100, PrimaryKey: []string{"id"}},
	}}
	small := p.TotalDataGB(1)
	p.Tables["t"] = Table{Rows: 1000, RowBytes: 100, PrimaryKey: []string{"id"}}
	large := p.TotalDataGB(1)
	if !(large > small) {
		t.Fatalf("size did not grow: small=%v large=%v", small, large)
	}
}

func tpccLikeProfile() Profile {
	tables := map[string]Table{}
	add := func(name string, cols []Column, pk []string, indexes ...Index) {
		tables[name] = Table{
			Rows: 1000, RowBytes: 100, Columns: cols, PrimaryKey: pk,
			Indexes: indexes,
		}
	}
	ints := []Column{{Name: "id", Type: "bigint"}, {Name: "parent_id", Type: "bigint"}}
	add("warehouse", ints, []string{"id"})
	add("district", ints, []string{"id"})
	add("customer", append(ints, Column{Name: "name", Type: "text"}), []string{"id"},
		Index{Name: "customer_name_idx", Columns: []string{"name"}, KeyBytes: 32})
	add("history", ints, nil)
	add("new_order", ints, []string{"id"})
	add("oorder", append(ints, Column{Name: "customer_id", Type: "bigint"}), []string{"id"},
		Index{Name: "oorder_customer_idx", Columns: []string{"parent_id", "customer_id"}, KeyBytes: 16})
	add("order_line", ints, []string{"id"})
	add("item", ints, []string{"id"})
	add("stock", ints, []string{"id"})
	return Profile{Tables: tables}
}
