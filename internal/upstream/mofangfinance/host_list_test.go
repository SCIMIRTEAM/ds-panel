package mofangfinance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func mockHostList(t *testing.T, page func(int) any) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		if r.Method != "GET" || r.URL.Path != "/host/list" || r.URL.Query().Get("limit") != "50" || r.URL.Query().Get("page") != strconv.Itoa(n) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body := page(n)
		if body == nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(Credentials{BaseURL: srv.URL})
	c.sess.jwtExp = time.Now().Add(time.Hour)
	c.sess.jwt = t.Name()
	return c, &calls
}

func hostRows(start, count int) []any {
	list := make([]any, count)
	for i := range list {
		list[i] = map[string]any{"id": start + i, "domainstatus": "Active"}
	}
	return list
}

func TestHostListPagination(t *testing.T) {
	for _, total := range []int{0, 50, 51, 150} {
		t.Run(fmt.Sprint(total), func(t *testing.T) {
			c, calls := mockHostList(t, func(page int) any {
				start := (page - 1) * 50
				if start > total {
					return nil
				}
				return map[string]any{"status": 200, "data": map[string]any{"list": hostRows(start+1, min(50, total-start)), "total": strconv.Itoa(total), "page": page}}
			})
			statuses, complete, err := c.ListHostIDs(context.Background())
			if err != nil || !complete || len(statuses) != total || int(calls.Load()) != max(1, (total+49)/50) {
				t.Fatalf("total=%d complete=%t requests=%d err=%v", len(statuses), complete, calls.Load(), err)
			}
			if total > 50 && statuses["51"] != "active" {
				t.Fatal("missing second page")
			}
		})
	}
}

func TestUntrustedHostLists(t *testing.T) {
	data := func(rows any, total any) any { return map[string]any{"status": 200, "host": rows, "count": total} }
	first := data(hostRows(1, 50), 150)
	for _, tc := range []struct {
		name      string
		responses []any
		wantErr   bool
	}{
		{"middle page failed", []any{first, nil}, true},
		{"repeated first page", []any{first, first}, true},
		{"overlapping pages", []any{first, data(hostRows(50, 50), 150)}, true},
		{"changed total", []any{first, data(hostRows(51, 50), 100)}, true},
		{"truncated", []any{first, data([]any{}, 150)}, true},
		{"bad total", []any{data([]any{}, "many")}, true},
		{"too many", []any{data(hostRows(1, 1), 0)}, true},
		{"missing list", []any{map[string]any{"status": 200, "data": map[string]int{"total": 0}}}, true},
		{"null list", []any{data(nil, 0)}, true},
		{"bad row", []any{data([]any{nil}, 1)}, true},
		{"missing id", []any{data([]any{map[string]any{}}, 1)}, true},
		{"wrong page", []any{map[string]any{"status": 200, "page": 2, "list": []any{}, "total": 0}}, true},
		{"unknown total", []any{map[string]any{"status": 200, "list": hostRows(1, 50)}, map[string]any{"status": 200, "list": []any{}}}, false},
		{"unknown empty", []any{map[string]any{"status": 200, "list": []any{}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := mockHostList(t, func(page int) any {
				if page > len(tc.responses) {
					return nil
				}
				return tc.responses[page-1]
			})
			_, complete, err := c.ListHostIDs(context.Background())
			if complete || (err != nil) != tc.wantErr || int(calls.Load()) != len(tc.responses) {
				t.Fatalf("complete=%t err=%v requests=%d", complete, err, calls.Load())
			}
		})
	}
}

func TestLegacyOrderUsesSecondPageAndStopsOnListFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			c, calls := mockHostList(t, func(page int) any {
				rows := hostRows(1, 50)
				if page == 2 {
					if fail {
						return nil
					}
					rows = []any{map[string]any{"id": 51, "invoice_id": 123, "productid": 12, "domainstatus": "Active"}}
				}
				return map[string]any{"status": 200, "count": 51, "host": rows}
			})
			c.UseOrderInvoice("123", false, nil, nil, nil)
			res, err := c.CreateOrder(context.Background(), OrderRequest{ProductID: "12"})
			if calls.Load() != 2 || (err != nil) != fail || res == nil || res.InvoiceID != "123" || (!fail && res.HostID != "51") {
				t.Fatalf("lookup failed calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestHostListMissingStatusIsIncomplete(t *testing.T) {
	c, _ := mockHostList(t, func(int) any {
		return map[string]any{"status": 200, "total": 1, "list": []any{map[string]int{"id": 7}}}
	})
	if _, complete, err := c.ListHostIDs(context.Background()); err != nil || complete {
		t.Fatalf("complete=%v err=%v", complete, err)
	}
}
