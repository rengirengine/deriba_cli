package repair

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
)

// Crew runs each repair in the process that has the required permission: this process, or the helper, which
// runs as root.
type Crew struct {
	Own *Engine

	helperSocket string
	// helper is nil if the helper is not installed or not running. It is atomic, because several goroutines of
	// the recorder use the crew.
	helper atomic.Pointer[HelperClient]
}

func NewCrew(own *Engine, helperSocket string) *Crew {
	crew := &Crew{Own: own, helperSocket: helperSocket}
	crew.FindHelper()
	return crew
}

// FindHelper checks again whether the helper is running, because the user can install or remove it while the
// recorder is running.
func (crew *Crew) FindHelper() {
	helper := &HelperClient{SocketPath: crew.helperSocket}
	if crew.Own.Permission <= PermissionOfNobody || crew.Own.Permission >= PermissionOfRoot || !helper.IsRunning() {
		helper = nil
	}
	crew.helper.Store(helper)
}

func (crew *Crew) Permission() Permission {
	if crew.helper.Load() != nil {
		return PermissionOfRoot
	}
	return crew.Own.Permission
}

func (crew *Crew) Look(ctx context.Context) Situation { return crew.Own.Look(ctx) }

// Records returns the repairs of this process and of the helper, the latest first.
func (crew *Crew) Records() ([]Record, error) {
	records, err := crew.Own.Records()
	helper := crew.helper.Load()
	if err != nil || helper == nil {
		return records, err
	}
	_, err = helper.send(context.Background(), helperRequest{Kind: requestRecords}, func(record Record) {
		if record.isKnown() {
			records = append(records, record)
		}
	})
	slices.SortStableFunc(records, func(one Record, other Record) int { return strings.Compare(other.ID, one.ID) })
	return records, err
}

// Perform runs a repair. Repairs that open a page or disconnect a VPN run in this process, because they
// require the login session of the user. If the context is canceled, the previous settings are restored.
func (crew *Crew) Perform(ctx context.Context, id ID, origin Origin, report func(Record)) (Record, error) {
	repair, isKnown := Find(id)
	helper := crew.helper.Load()
	if helper == nil || isKnown && repair.Needs == PermissionOfEveryone {
		return crew.Own.Perform(ctx, id, origin, report)
	}
	return helper.send(ctx, helperRequest{Kind: requestRepair, Repair: id, Origin: origin}, report)
}

// Undo undoes the repair with this record ID. If the ID is empty, it undoes the repair that Undoable returns.
func (crew *Crew) Undo(ctx context.Context, recordID string, report func(Record)) (Record, error) {
	if recordID == "" {
		records, err := crew.Records()
		if err != nil {
			return Record{}, err
		}
		latest, isFound := Undoable(records)
		if !isFound {
			return Record{}, ErrNothingToUndo
		}
		recordID = latest.ID
	}
	record, err := crew.Own.Undo(ctx, recordID, report)
	helper := crew.helper.Load()
	if helper == nil || !errors.Is(err, ErrNothingToUndo) {
		return record, err
	}
	return helper.send(ctx, helperRequest{Kind: requestUndo, RecordID: recordID}, report)
}
