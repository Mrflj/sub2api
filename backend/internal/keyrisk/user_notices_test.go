package keyrisk

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
)

func TestUserNoticesScansObservedIPTextArray(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	config, err := json.Marshal(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery(`SELECT config FROM key_risk_control WHERE singleton`).
		WillReturnRows(sqlmock.NewRows([]string{"config"}).AddRow(config))

	keyIDs, _ := pq.Array([]int64{11}).Value()
	names, _ := pq.Array([]string{"production-key"}).Value()
	ips, _ := pq.Array([]string{"192.0.2.1", "2001:db8::1"}).Value()
	first := time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC)
	last := first.Add(time.Minute)
	mock.ExpectQuery(`SELECT e\.id,r\.generation,e\.rule,e\.state,`).
		WithArgs(int64(1), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "generation", "rule", "state", "key_ids", "names", "ips", "first_seen", "last_seen", "acknowledged_at", "attempts",
		}).AddRow(int64(7), int64(2), "key_ip_spread", "pending", keyIDs, names, ips, first, last, nil, 0))

	notices, err := (&Service{DB: db}).UserNotices(context.Background(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(notices) != 1 || !reflect.DeepEqual(notices[0].IPs, []string{"192.0.2.1", "2001:db8::1"}) {
		t.Fatalf("unexpected notices: %#v", notices)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
