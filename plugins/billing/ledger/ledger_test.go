package ledger

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/plugins/billing/store"
)

var errStore = errors.New("store unavailable")

type stubStore struct {
	store.Store
	appended  store.LedgerEntry
	appendErr error
	listErr   error
	entries   []store.LedgerEntry
}

func (s *stubStore) AppendLedger(_ context.Context, entry store.LedgerEntry) error {
	s.appended = entry
	return s.appendErr
}

func (s *stubStore) ListLedger(_ context.Context, _, _ string) ([]store.LedgerEntry, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.entries, nil
}

func fixedClock() func() time.Time {
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("UTC-3", -3*60*60))
	return func() time.Time { return at }
}

func TestRecordAppendsTimestampedEntry(t *testing.T) {
	ctx := context.Background()
	st := &stubStore{}
	book := New(st, fixedClock())

	entry, err := book.Record(ctx, "billing-1", store.LedgerDebit, 2.5, "inv-1")
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if !strings.HasPrefix(entry.ID, "led-") || len(entry.ID) != len("led-")+8 {
		t.Fatalf("entry id = %q, want led-<8hex>", entry.ID)
	}
	if entry.AccountID != "billing-1" || entry.Kind != store.LedgerDebit || entry.Amount != 2.5 || entry.Ref != "inv-1" {
		t.Fatalf("entry = %+v", entry)
	}
	if want := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC); !entry.Timestamp.Equal(want) {
		t.Fatalf("timestamp = %s, want %s in UTC", entry.Timestamp, want)
	}
	if st.appended != entry {
		t.Fatalf("appended = %+v, want %+v", st.appended, entry)
	}
}

func TestRecordRejectsInvalidEntries(t *testing.T) {
	ctx := context.Background()
	book := New(&stubStore{}, fixedClock())

	cases := []struct {
		name      string
		accountID string
		kind      string
		amount    float64
	}{
		{"missing account", "", store.LedgerDebit, 1},
		{"unknown kind", "billing-1", "transfer", 1},
		{"negative amount", "billing-1", store.LedgerCredit, -0.01},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := book.Record(ctx, testCase.accountID, testCase.kind, testCase.amount, "ref"); err == nil {
				t.Fatalf("Record(%+v) should fail", testCase)
			}
		})
	}
}

func TestRecordPropagatesStoreError(t *testing.T) {
	ctx := context.Background()
	book := New(&stubStore{appendErr: errStore}, fixedClock())

	_, err := book.Record(ctx, "billing-1", store.LedgerCredit, 0, "account-open")
	if !errors.Is(err, errStore) {
		t.Fatalf("Record error = %v, want wrapped store error", err)
	}
}

func TestListReturnsEntriesAndWrapsErrors(t *testing.T) {
	ctx := context.Background()
	want := []store.LedgerEntry{{ID: "led-1", AccountID: "billing-1", Kind: store.LedgerDebit, Amount: 1.5}}
	book := New(&stubStore{entries: want}, fixedClock())

	entries, err := book.List(ctx, "proj-1", "2026-12")
	if err != nil || len(entries) != 1 || entries[0].ID != "led-1" {
		t.Fatalf("List = %+v, %v", entries, err)
	}

	failing := New(&stubStore{listErr: errStore}, fixedClock())
	if _, err := failing.List(ctx, "proj-1", "2026-12"); !errors.Is(err, errStore) {
		t.Fatalf("List error = %v, want wrapped store error", err)
	}
}
