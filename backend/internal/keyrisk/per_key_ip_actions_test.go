package keyrisk

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestObservedIPsCanonicalizesAndDeduplicates(t *testing.T) {
	got := ObservedIPs([]string{"192.0.2.1", "::ffff:192.0.2.1", "2001:db8::1", "bad", "192.0.2.1/32", "fe80::1%eth0"})
	want := []string{"192.0.2.1", "2001:db8::1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ObservedIPs() = %#v, want %#v", got, want)
	}
}

func TestAddObservedIPRuleUpdatesOnlySelectedACL(t *testing.T) {
	for _, action := range []string{"whitelist", "blacklist"} {
		t.Run(action, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			s := &Service{DB: db}
			mock.ExpectBegin()
			mock.ExpectQuery(`(?s)SELECT k.id FROM key_risk_events.*FOR UPDATE OF e,k`).
				WithArgs(int64(8), int64(3), int64(11), int64(7), "192.0.2.1").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
			mock.ExpectQuery(`(?s)UPDATE api_keys k SET.*ip_whitelist=CASE WHEN \$2='whitelist'.*ip_blacklist=CASE WHEN \$2='blacklist'.*RETURNING k.key`).
				WithArgs(int64(11), action, "192.0.2.1", int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"key"}).AddRow("sk-test"))
			mock.ExpectCommit()
			key, err := s.AddObservedIPRule(context.Background(), 7, 8, 3, 11, "::ffff:192.0.2.1", action)
			if err != nil || key != "sk-test" {
				t.Fatalf("key=%q err=%v", key, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAddObservedIPRuleRejectsInvalidInputsAndStaleEvidence(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Service{DB: db}
	for _, tt := range []struct{ ip, action string }{{"192.0.2.1/32", "blacklist"}, {"192.0.2.1", "other"}, {"fe80::1%eth0", "whitelist"}} {
		if _, err := s.AddObservedIPRule(context.Background(), 7, 8, 3, 11, tt.ip, tt.action); err == nil {
			t.Fatalf("accepted invalid IP/action: %#v", tt)
		}
	}
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT k.id FROM key_risk_events.*FOR UPDATE OF e,k`).
		WithArgs(int64(8), int64(3), int64(11), int64(7), "192.0.2.2").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()
	_, err = s.AddObservedIPRule(context.Background(), 7, 8, 3, 11, "192.0.2.2", "blacklist")
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale/non-evidence IP error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
