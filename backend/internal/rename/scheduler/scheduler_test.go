package scheduler

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/runoobjerry/Rename_Studio_Go/backend/internal/fault"
)

func TestProviderBudgetSharesSlotsAndPacesConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(map[string]Limits{
			"drive": {MaxConcurrency: 2, MinInterval: 200 * time.Millisecond},
			"local": {MaxConcurrency: 1},
		})
		op := func(provider, id string) *Operation {
			return s.Operation(t.Context(), provider, Connection{ID: id, Revision: 1})
		}
		a, b, local := op("drive", "a"), op("drive", "b"), op("local", "local")
		started := make(chan string, 4)
		release := make(chan struct{})
		defer close(release)
		send := func(op *Operation, id string, hold bool) {
			ctx, _ := op.Work()
			_ = Attempt(ctx, nil, func(context.Context) error {
				started <- id
				if hold {
					<-release
				}
				return nil
			})
		}
		expect := func(want string) {
			t.Helper()
			select {
			case got := <-started:
				if got != want {
					t.Fatalf("started %s, want %s", got, want)
				}
			default:
				t.Fatalf("expected %s to start", want)
			}
		}
		go send(a, "a1", true)
		synctest.Wait()
		expect("a1")

		go send(a, "a2", false)
		synctest.Wait()
		go send(b, "b1", true)
		go send(local, "local", false)
		synctest.Wait()
		expect("local")
		time.Sleep(199 * time.Millisecond)
		synctest.Wait()
		if len(started) != 0 {
			t.Fatal("drive write ignored the minimum interval")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		expect("b1")
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if len(started) != 0 {
			t.Fatal("drive write exceeded the provider-wide in-flight limit")
		}
	})
}

func TestUnknownPausesNewWritesAndLetsOtherConnectionProceed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(map[string]Limits{"drive": {MaxConcurrency: 1}})
		a := s.Operation(t.Context(), "drive", Connection{ID: "a", Revision: 1})
		b := s.Operation(t.Context(), "drive", Connection{ID: "b", Revision: 1})
		ctx, work := a.Work()
		started, release, classified := make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			_ = Attempt(ctx, nil, func(context.Context) error {
				close(started)
				<-release
				return &fault.Error{Code: fault.RenameOutcomeUnknown}
			})
			close(classified)
		}()
		<-started

		anotherA, _ := a.Work()
		aResult := make(chan error, 1)
		go func() {
			aResult <- Attempt(anotherA, nil, func(context.Context) error {
				return errors.New("second write reached the provider")
			})
		}()
		anotherB, _ := b.Work()
		bResult := make(chan error, 1)
		go func() { bResult <- Attempt(anotherB, nil, func(context.Context) error { return nil }) }()
		synctest.Wait()
		close(release)
		<-classified
		synctest.Wait()
		select {
		case err := <-bResult:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Error("the other connection should proceed during reconciliation")
		}
		work.Resolve(true)
		if err := <-aResult; !errors.Is(err, ErrStopped) {
			t.Fatalf("queued write returned %v after unresolved write", err)
		}
	})
}

func TestDispatchDeadlineDoesNotCancelAdmittedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		op := New(nil).Operation(ctx, "drive", Connection{ID: "a", Revision: 1})
		first, _ := op.Work()
		started := make(chan struct{})
		inFlight := make(chan error, 1)
		go func() {
			inFlight <- Attempt(first, nil, func(ctx context.Context) error {
				close(started)
				time.Sleep(2 * time.Second)
				return ctx.Err()
			})
		}()
		<-started

		second, _ := op.Work()
		err := Attempt(second, nil, func(context.Context) error {
			return errors.New("queued write reached provider after deadline")
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("queued write returned %v", err)
		}
		if err := <-inFlight; err != nil {
			t.Fatalf("admitted write was canceled: %v", err)
		}
	})
}
