package interlude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// Row is a table row: free-form, since tables are developer-defined. Numbers
// decode as json.Number, so a bigint survives intact; call its Int64 or
// Float64 method for the value.
type Row = map[string]any

// FilterOp is a comparison in a Filter.
type FilterOp string

// The comparisons a Filter can make.
const (
	// Eq to OpLte compare with the value, which the server converts to the
	// column's type. OpGt to OpLte are not available on boolean, uuid or
	// jsonb columns.
	OpEq  FilterOp = "eq"
	OpNeq FilterOp = "neq"
	OpGt  FilterOp = "gt"
	OpGte FilterOp = "gte"
	OpLt  FilterOp = "lt"
	OpLte FilterOp = "lte"
	// OpContains is a case-insensitive substring match, text columns only.
	OpContains FilterOp = "contains"
	// OpIs takes the value "null" or "not_null".
	OpIs FilterOp = "is"
)

// Filter is one condition on a column. Every filter in a list must hold
// (AND). Filters only narrow what the table's access rules already let the
// caller read.
type Filter struct {
	Column string
	Op     FilterOp
	// Value is a string, number or bool, sent as its plain text form.
	Value any
}

// ListOptions narrows and orders Table.List and Table.Page. The zero value
// asks for the server's defaults.
type ListOptions struct {
	Limit   int
	Offset  int
	OrderBy string
	// Order is "ASC" or "DESC".
	Order   string
	Filters []Filter
}

// Page is one page of rows, and whether another follows. There is no total
// count by design; ask for the next page with Offset until HasMore is false.
type Page struct {
	Rows    []Row
	HasMore bool
}

// Measure is what Table.Summarize computes.
type Measure string

// The measures Table.Summarize can compute.
const (
	MeasureCount Measure = "count"
	// MeasureSum and MeasureAvg need a number column.
	MeasureSum Measure = "sum"
	MeasureAvg Measure = "avg"
	// MeasureMin and MeasureMax need a number, text or date column.
	MeasureMin Measure = "min"
	MeasureMax Measure = "max"
)

// SummarizeOptions configures Table.Summarize. The zero value counts every
// row the caller can read.
type SummarizeOptions struct {
	// Measure defaults to MeasureCount.
	Measure Measure
	// Column is the column to measure. Not needed for a count.
	Column string
	// GroupBy gives one result per value of this column, largest first (at
	// most 50).
	GroupBy string
	Filters []Filter
}

// Summary is the result of Table.Summarize.
type Summary struct {
	// Groups has one entry when ungrouped (Key nil), one per group otherwise.
	Groups []SummaryGroup `json:"groups"`
	// Truncated is true when a grouped summary had more than 50 groups.
	Truncated bool `json:"truncated"`
}

// SummaryGroup is one result of a summary. Value is a json.Number, a string
// (min or max of a text or date column), or nil.
type SummaryGroup struct {
	Key   any `json:"key"`
	Value any `json:"value"`
}

// MatchingOptions says which rows a bulk change or delete applies to, and
// how many you expect it to touch. If the filters match a different number
// when the request runs, nothing changes and the call fails with code
// "row_count_mismatch" (see Error.RowCountMismatch). At least one filter; at
// most 10,000 rows.
type MatchingOptions struct {
	Filters  []Filter
	Expected int
}

// Table reads and writes one table's rows. Get one from Client.Table (as your
// server) or UserScope.Table (as one of your app's users).
type Table struct {
	t *transport
	// creds is resolved per request, so a Table held across a later
	// Account.SignIn uses the session.
	creds func() credentials
	path  string
	// tables and name locate the table itself, for Create.
	tables, name string
	err          error
}

// Column is one column for Table.Create. The zero value of every option is
// the default: nullable, not unique, no default value. id, created_at and
// updated_at exist on every table already and are never declared.
type Column struct {
	Name string
	// Type is text, integer, bigint, boolean, uuid, jsonb, timestamptz,
	// numeric or date.
	Type    string
	NotNull bool
	Unique  bool
	// Default is the value for rows that do not set one, e.g. 0, true or
	// "draft". Nil means none.
	Default any
}

// Create creates this table and any of columns it lacks. What already exists
// is left as it is, so a setup program can run any number of times. Needs the
// API key. Returns the names of the columns added this time.
//
//	added, err := client.Table("events").Create(ctx, []interlude.Column{
//		{Name: "title", Type: "text", NotNull: true},
//		{Name: "slug", Type: "text", NotNull: true, Unique: true},
//		{Name: "venue", Type: "text"},
//	})
func (t *Table) Create(ctx context.Context, columns []Column) ([]string, error) {
	if t.err != nil {
		return nil, t.err
	}
	if _, err := t.createIgnoring(ctx, "table_already_exists", t.tables, map[string]any{"name": t.name}); err != nil {
		return nil, err
	}
	added := []string{}
	for _, c := range columns {
		body := map[string]any{"name": c.Name, "type": c.Type}
		if c.NotNull {
			body["nullable"] = false
		}
		if c.Unique {
			body["unique"] = true
		}
		if c.Default != nil {
			body["default"] = formatValue(c.Default)
		}
		created, err := t.createIgnoring(ctx, "column_already_exists", t.tables+"/"+segment(t.name)+"/columns", body)
		if err != nil {
			return added, err
		}
		if created {
			added = append(added, c.Name)
		}
	}
	return added, nil
}

// Access is who an access rule lets through.
type Access string

// The access an AccessRules operation can grant.
const (
	// AccessOwner allows rows whose OwnerColumn is the user's id.
	AccessOwner Access = "owner"
	// AccessOwnerOrManager also allows rows whose ManagerColumn is the
	// user's id. Select and Delete only.
	AccessOwnerOrManager Access = "owner_or_manager"
	// AccessOrg allows members of the organization in OrgColumn.
	AccessOrg Access = "org"
	// AccessOrgAdmin allows that organization's owners and admins.
	AccessOrgAdmin Access = "org_admin"
	// AccessPublic allows anyone, signed in or not. Select only.
	AccessPublic Access = "public"
	// AccessNone allows no end user.
	AccessNone Access = "none"
)

// AccessRules are a table's rules for your app's users. All four operations,
// every time.
type AccessRules struct {
	// OwnerColumn is a uuid column holding the owning user's id. Required
	// when any operation is AccessOwner or AccessOwnerOrManager.
	OwnerColumn string
	// ManagerColumn is a uuid column naming a second user who may read and
	// delete the row, such as the owner of the list a claim was made on.
	// Required when any operation is AccessOwnerOrManager.
	ManagerColumn string
	// OrgColumn is a uuid column holding the row's organization (Orgs).
	// Required when any operation is AccessOrg or AccessOrgAdmin.
	OrgColumn                      string
	Select, Insert, Update, Delete Access
}

// SetAccess sets which rows your app's users may read and write. A new table
// lets them do nothing until this is set. Needs the project owner's account
// session (Client.Account.SignIn), not the API key.
func (t *Table) SetAccess(ctx context.Context, rules AccessRules) error {
	if t.err != nil {
		return t.err
	}
	_, err := t.t.sendAs(ctx, t.creds(), request{
		method: http.MethodPut,
		path:   t.tables + "/" + segment(t.name) + "/access",
		body: map[string]any{
			"owner_column":   rules.OwnerColumn,
			"manager_column": rules.ManagerColumn,
			"org_column":     rules.OrgColumn,
			"select":         rules.Select,
			"insert":         rules.Insert,
			"update":         rules.Update,
			"delete":         rules.Delete,
		},
	})
	return err
}

// createIgnoring POSTs body to path; false, not an error, when it fails only
// because what it creates already exists.
func (t *Table) createIgnoring(ctx context.Context, exists, path string, body any) (bool, error) {
	_, err := t.t.sendAs(ctx, t.creds(), request{method: http.MethodPost, path: path, body: body})
	var e *Error
	if errors.As(err, &e) && e.Code == exists {
		return false, nil
	}
	return err == nil, err
}

// Table returns a table's rows, as your server.
//
// Requests carry the API key when there is one, otherwise the account
// credential. With neither, only the publishable key is sent, which reaches
// tables marked public and nothing else. To act as one of your app's users,
// within the table's access rules, use AsUser instead.
func (c *Client) Table(name string) *Table {
	projectID, err := c.requireProjectID("Table")
	return &Table{t: c.t, creds: c.serverCredentials, path: rowsPath(projectID, name), tables: tablesPath(projectID), name: name, err: err}
}

func tablesPath(projectID string) string {
	return "/projects/" + segment(projectID) + "/tables"
}

func rowsPath(projectID, table string) string {
	return "/projects/" + segment(projectID) + "/tables/" + segment(table) + "/rows"
}

// List returns the matching rows. For paging use Page, which also says
// whether there are more.
func (t *Table) List(ctx context.Context, opts *ListOptions) ([]Row, error) {
	p, err := t.Page(ctx, opts)
	if err != nil {
		return nil, err
	}
	return p.Rows, nil
}

// Page returns one page of rows, and whether another page follows.
//
//	for offset := 0; ; offset += 100 {
//		page, err := table.Page(ctx, &interlude.ListOptions{Limit: 100, Offset: offset})
//		if err != nil { ... }
//		handle(page.Rows)
//		if !page.HasMore { break }
//	}
func (t *Table) Page(ctx context.Context, opts *ListOptions) (*Page, error) {
	q := url.Values{}
	if opts != nil {
		if opts.Limit > 0 {
			q.Set("limit", strconv.Itoa(opts.Limit))
		}
		if opts.Offset > 0 {
			q.Set("offset", strconv.Itoa(opts.Offset))
		}
		if opts.OrderBy != "" {
			q.Set("order_by", opts.OrderBy)
		}
		if opts.Order != "" {
			q.Set("order", opts.Order)
		}
		addFilters(q, opts.Filters)
	}
	res, err := t.send(ctx, request{method: http.MethodGet, query: q})
	if err != nil {
		return nil, err
	}
	rows := []Row{}
	if err := res.decode(&rows); err != nil {
		return nil, err
	}
	return &Page{Rows: rows, HasMore: res.hasMore}, nil
}

// Summarize returns the count, total, average, lowest or highest of the
// matching rows.
func (t *Table) Summarize(ctx context.Context, opts *SummarizeOptions) (*Summary, error) {
	q := url.Values{}
	if opts != nil {
		if opts.Measure != "" {
			q.Set("measure", string(opts.Measure))
		}
		if opts.Column != "" {
			q.Set("column", opts.Column)
		}
		if opts.GroupBy != "" {
			q.Set("group_by", opts.GroupBy)
		}
		addFilters(q, opts.Filters)
	}
	var s Summary
	if err := t.do(ctx, request{method: http.MethodGet, path: "/summary", query: q}, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Get returns one row by ID.
func (t *Table) Get(ctx context.Context, id string) (Row, error) {
	var row Row
	if err := t.do(ctx, request{method: http.MethodGet, path: "/" + segment(id)}, &row); err != nil {
		return nil, err
	}
	return row, nil
}

// Insert adds a row and returns it as stored.
func (t *Table) Insert(ctx context.Context, row Row) (Row, error) {
	var out Row
	if err := t.do(ctx, request{method: http.MethodPost, body: row}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Update sets row's fields on the row with this ID, and returns it as stored.
func (t *Table) Update(ctx context.Context, id string, row Row) (Row, error) {
	var out Row
	if err := t.do(ctx, request{method: http.MethodPatch, path: "/" + segment(id), body: row}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes the row with this ID.
func (t *Table) Delete(ctx context.Context, id string) error {
	return t.do(ctx, request{method: http.MethodDelete, path: "/" + segment(id)}, nil)
}

// UpdateMatching sets row's fields on every matching row, and returns how many
// changed. Needs the API key or an account; an end user cannot.
func (t *Table) UpdateMatching(ctx context.Context, row Row, opts MatchingOptions) (int64, error) {
	var out struct {
		Affected int64 `json:"affected"`
	}
	err := t.do(ctx, request{method: http.MethodPatch, query: matchingQuery(opts), body: row}, &out)
	return out.Affected, err
}

// DeleteMatching deletes every matching row, and returns how many were
// deleted. Needs the API key or an account; an end user cannot.
func (t *Table) DeleteMatching(ctx context.Context, opts MatchingOptions) (int64, error) {
	var out struct {
		Affected int64 `json:"affected"`
	}
	err := t.do(ctx, request{method: http.MethodDelete, query: matchingQuery(opts)}, &out)
	return out.Affected, err
}

func (t *Table) send(ctx context.Context, r request) (result, error) {
	if t.err != nil {
		return result{}, t.err
	}
	r.path = t.path + r.path
	return t.t.sendAs(ctx, t.creds(), r)
}

func (t *Table) do(ctx context.Context, r request, v any) error {
	res, err := t.send(ctx, r)
	if err != nil {
		return err
	}
	return res.decode(v)
}

func addFilters(q url.Values, filters []Filter) {
	for _, f := range filters {
		q.Add("filter", fmt.Sprintf("%s.%s.%s", f.Column, f.Op, formatValue(f.Value)))
	}
}

func formatValue(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		// Not %v, which writes large values as 1e+21.
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	default:
		return fmt.Sprint(v)
	}
}

func matchingQuery(opts MatchingOptions) url.Values {
	q := url.Values{}
	addFilters(q, opts.Filters)
	q.Set("expected", strconv.Itoa(opts.Expected))
	return q
}

// ColumnInfo is a column as the API describes it.
type ColumnInfo struct {
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	Nullable   bool    `json:"nullable"`
	Default    *string `json:"default"`
	Unique     bool    `json:"unique"`
	PrimaryKey bool    `json:"primary_key"`
}

// Columns returns the table's columns, system columns included. Needs the API
// key or the owner's account session.
func (t *Table) Columns(ctx context.Context) ([]ColumnInfo, error) {
	if t.err != nil {
		return nil, t.err
	}
	var out []ColumnInfo
	return out, t.t.do(ctx, t.creds(), request{method: http.MethodGet, path: t.tables + "/" + segment(t.name) + "/columns"}, &out)
}

// TableInfo is one of the project's tables. RowEstimate is nil until the
// table is first analysed.
type TableInfo struct {
	Name        string `json:"name"`
	RowEstimate *int64 `json:"row_estimate"`
}

// ListTables returns the project's tables. Needs the API key or an account
// session.
func (c *Client) ListTables(ctx context.Context) ([]TableInfo, error) {
	projectID, err := c.requireProjectID("ListTables")
	if err != nil {
		return nil, err
	}
	var out []TableInfo
	return out, c.t.do(ctx, c.serverCredentials(), request{method: http.MethodGet, path: tablesPath(projectID)}, &out)
}
