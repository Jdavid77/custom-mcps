package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type fakeStore struct {
	items          []item
	folders        []string
	listErr        error
	failOn         map[string]bool
	deleted        []string
	deletedFolders []string
}

func (f *fakeStore) List(context.Context, string) ([]item, []string, error) {
	return f.items, f.folders, f.listErr
}

func (f *fakeStore) Delete(_ context.Context, name string) error {
	if f.failOn[name] {
		return errors.New("denied")
	}
	f.deleted = append(f.deleted, name)
	return nil
}

func (f *fakeStore) DeleteFolder(_ context.Context, name string) error {
	if f.failOn[name] {
		return errors.New("denied")
	}
	f.deletedFolders = append(f.deletedFolders, name)
	return nil
}

type fakeRefs struct {
	keys []string
	err  error
}

func (f fakeRefs) Keys(context.Context) (map[string]bool, error) {
	keys := map[string]bool{}
	for _, k := range f.keys {
		keys[k] = true
	}
	return keys, f.err
}

func items(names ...string) []item {
	var out []item
	for _, n := range names {
		out = append(out, item{n, "STATIC_SECRET"})
	}
	return out
}

func TestUnused(t *testing.T) {
	all := items("/apps/used", "/apps/written-without-slash", "/apps/orphan", "/cert-manager/cf")
	tests := []struct {
		name           string
		refs           fakeRefs
		wantErr        bool
		wantUnused     []unusedItem
		wantTotal      int
		wantReferenced int
	}{
		{
			name: "reports unreferenced items and marks protected ones",
			refs: fakeRefs{keys: []string{"/apps/used", "apps/written-without-slash"}},
			wantUnused: []unusedItem{
				{"/apps/orphan", "STATIC_SECRET", false},
				{"/cert-manager/cf", "STATIC_SECRET", true},
			},
			wantTotal:      4,
			wantReferenced: 2,
		},
		{name: "reports nothing when references fail", refs: fakeRefs{err: errors.New("k8s down")}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report, err := audit{&fakeStore{items: all}, tt.refs}.Unused(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tt.wantErr)
			}
			if !slices.Equal(report.Unused, tt.wantUnused) {
				t.Errorf("unused = %v, want %v", report.Unused, tt.wantUnused)
			}
			if report.TotalItems != tt.wantTotal || report.ReferencedKeys != tt.wantReferenced {
				t.Errorf("totals = %d/%d, want %d/%d", report.TotalItems, report.ReferencedKeys, tt.wantTotal, tt.wantReferenced)
			}
		})
	}
}
func TestDeleteUnused(t *testing.T) {
	all := items("/apps/used", "/apps/orphan", "/apps/other-orphan", "/cert-manager/cf")
	refs := fakeRefs{keys: []string{"apps/used"}}
	tests := []struct {
		name        string
		names       []string
		failOn      map[string]bool
		wantDeleted []string
		wantSkipped []string
		wantFailed  []string
	}{
		{name: "deletes unused", names: []string{"/apps/orphan", "apps/other-orphan"}, wantDeleted: []string{"/apps/orphan", "/apps/other-orphan"}},
		{name: "skips referenced", names: []string{"/apps/used"}, wantSkipped: []string{"/apps/used"}},
		{name: "skips missing", names: []string{"/apps/ghost"}, wantSkipped: []string{"/apps/ghost"}},
		{name: "deletes a duplicate once", names: []string{"/apps/orphan", "/apps/orphan"}, wantDeleted: []string{"/apps/orphan"}, wantSkipped: []string{"/apps/orphan"}},
		{name: "never deletes protected", names: []string{"/cert-manager/cf", "cert-manager/cf"}, wantSkipped: []string{"/cert-manager/cf", "cert-manager/cf"}},
		{name: "one failure does not stop the rest", names: []string{"/apps/orphan", "/apps/other-orphan"}, failOn: map[string]bool{"/apps/orphan": true}, wantDeleted: []string{"/apps/other-orphan"}, wantFailed: []string{"/apps/orphan"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{items: all, failOn: tt.failOn}
			out, err := audit{store, refs}.DeleteUnused(context.Background(), tt.names)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(out.Deleted, orEmpty(tt.wantDeleted)) || !slices.Equal(store.deleted, tt.wantDeleted) {
				t.Errorf("deleted = %v (store saw %v), want %v", out.Deleted, store.deleted, tt.wantDeleted)
			}
			if got := names(out.Skipped); !slices.Equal(got, tt.wantSkipped) {
				t.Errorf("skipped = %v, want %v", got, tt.wantSkipped)
			}
			if got := names(out.Failed); !slices.Equal(got, tt.wantFailed) {
				t.Errorf("failed = %v, want %v", got, tt.wantFailed)
			}
		})
	}
}

func TestDeleteUnusedDeletesNothingOnError(t *testing.T) {
	for name, a := range map[string]func(*fakeStore) audit{
		"list fails": func(s *fakeStore) audit {
			s.listErr = errors.New("akeyless down")
			return audit{s, fakeRefs{}}
		},
		"references fail": func(s *fakeStore) audit {
			return audit{s, fakeRefs{err: errors.New("k8s down")}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeStore{items: items("/apps/orphan")}
			if _, err := a(store).DeleteUnused(context.Background(), []string{"/apps/orphan"}); err == nil {
				t.Fatal("want error")
			}
			if len(store.deleted) != 0 {
				t.Errorf("deleted %v, want nothing", store.deleted)
			}
		})
	}
}

func names(items []skippedItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Name)
	}
	return out
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// fakeAkeylessAPI points akeylessAPI at handler until the test ends.
func fakeAkeylessAPI(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	old := akeylessAPI
	akeylessAPI = srv.URL
	t.Cleanup(func() {
		akeylessAPI = old
		srv.Close()
	})
}

func TestAkeylessStoreRefusesProtected(t *testing.T) {
	tests := []struct {
		name      string
		item      string
		wantErr   bool
		wantCalls int
	}{
		{name: "protected", item: "/cert-manager/cf", wantErr: true},
		{name: "protected without leading slash", item: "cert-manager/cf", wantErr: true},
		{name: "protected with double slash", item: "//cert-manager/cf", wantErr: true},
		{name: "unprotected", item: "/apps/orphan", wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			fakeAkeylessAPI(t, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				_, _ = w.Write([]byte("{}"))
			})
			err := akeylessStore{token: "t"}.Delete(context.Background(), tt.item)
			if (err != nil) != tt.wantErr || calls != tt.wantCalls {
				t.Errorf("Delete(%q): err=%v calls=%d, want error: %v, calls: %d", tt.item, err, calls, tt.wantErr, tt.wantCalls)
			}
		})
	}
}
func TestEmptyFolders(t *testing.T) {
	tests := []struct {
		name    string
		store   *fakeStore
		wantErr bool
		want    []string
	}{
		{
			name: "returns empty folders deepest first, leaving out / and protected",
			store: &fakeStore{
				items:   items("/apps/used", "/cert-manager/cf"),
				folders: []string{"/", "/apps", "/apps/old", "/apps/old/deeper", "/gone/", "/cert-manager", "/cert-manager/empty"},
			},
			want: []string{"/apps/old/deeper", "/apps/old", "/gone/"},
		},
		{
			name:    "fails when the listing fails",
			store:   &fakeStore{folders: []string{"/apps/old"}, listErr: errors.New("akeyless down")},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report, err := audit{tt.store, fakeRefs{}}.EmptyFolders(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tt.wantErr)
			}
			if !slices.Equal(report.Folders, tt.want) {
				t.Errorf("empty folders = %v, want %v", report.Folders, tt.want)
			}
		})
	}
}
func TestDeleteEmptyFolders(t *testing.T) {
	folders := []string{"/apps", "/apps/old", "/apps/old/deeper", "/cert-manager"}
	tests := []struct {
		name        string
		names       []string
		listErr     error
		wantErr     bool
		wantDeleted []string
		wantSkipped []string
	}{
		{
			// deepest first, so a parent is only removed after its children
			name:        "deletes empty folders deepest first, once each",
			names:       []string{"/apps/old", "apps/old/deeper", "/apps", "/cert-manager", "/", "/apps/old"},
			wantDeleted: []string{"/apps/old/deeper", "/apps/old"},
			wantSkipped: []string{"/apps/old", "/apps", "/cert-manager", "/"},
		},
		{name: "deletes nothing when the listing fails", names: []string{"/apps/old"}, listErr: errors.New("akeyless down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeStore{items: items("/apps/used"), folders: folders, listErr: tt.listErr}
			out, err := audit{store, fakeRefs{}}.DeleteEmptyFolders(context.Background(), tt.names)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tt.wantErr)
			}
			if !slices.Equal(out.Deleted, tt.wantDeleted) || !slices.Equal(store.deletedFolders, tt.wantDeleted) {
				t.Errorf("deleted = %v (store saw %v), want %v", out.Deleted, store.deletedFolders, tt.wantDeleted)
			}
			if got := names(out.Skipped); !slices.Equal(got, tt.wantSkipped) {
				t.Errorf("skipped = %v, want %v", got, tt.wantSkipped)
			}
		})
	}
}
func TestAkeylessStoreDeleteFolderGuards(t *testing.T) {
	const (
		empty      = `{"items":[],"folders":[]}`
		withItem   = `{"items":[{"item_name":"/apps/old/x","item_type":"STATIC_SECRET"}]}`
		withFolder = `{"items":[],"folders":["/apps/old/sub"]}`
	)
	tests := []struct {
		name        string
		folder      string
		listing     string
		wantErr     bool
		wantDeletes int
	}{
		{name: "root", folder: "/", listing: empty, wantErr: true},
		{name: "empty name", folder: "", listing: empty, wantErr: true},
		{name: "protected", folder: "/cert-manager", listing: empty, wantErr: true},
		{name: "protected without leading slash", folder: "cert-manager/", listing: empty, wantErr: true},
		{name: "under protected", folder: "/cert-manager/sub", listing: empty, wantErr: true},
		{name: "holds an item", folder: "/apps/old", listing: withItem, wantErr: true},
		{name: "holds a subfolder", folder: "/apps/old", listing: withFolder, wantErr: true},
		{name: "empty folder", folder: "/apps/old", listing: empty, wantDeletes: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deletes := 0
			fakeAkeylessAPI(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/list-items":
					_, _ = w.Write([]byte(tt.listing))
				case "/folder-delete":
					deletes++
					_, _ = w.Write([]byte("{}"))
				}
			})
			err := akeylessStore{token: "t"}.DeleteFolder(context.Background(), tt.folder)
			if (err != nil) != tt.wantErr || deletes != tt.wantDeletes {
				t.Errorf("DeleteFolder(%q): err=%v deletes=%d, want error: %v, deletes: %d", tt.folder, err, deletes, tt.wantErr, tt.wantDeletes)
			}
		})
	}
}
