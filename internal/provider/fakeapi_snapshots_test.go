// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/transip/gotransip/v6/vps"
)

// fakeSnapshot is a snapshot in the fake API. pending counts the GETs it
// still reports "creating"; removing is set once DELETE was called, and
// the next GET after that drops it.
type fakeSnapshot struct {
	vps.Snapshot
	pending   int
	reverting int
	removing  bool
	startVps  bool
}

//nolint:unparam // one source VPS is enough for these tests.
func (f *fakeAPI) addSnapshot(vpsName, name, description, created string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshots[vpsName] = append(f.snapshots[vpsName], &fakeSnapshot{Snapshot: vps.Snapshot{
		Name: name, Description: description, Status: vps.SnapshotStatusActive,
		DateTimeCreate: created, DiskSize: 157286400, OperatingSystem: "WindowsServer2025Standard",
	}})
}

func (f *fakeAPI) snapshotNames(vpsName string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	names := []string{}
	for _, s := range f.snapshots[vpsName] {
		names = append(names, s.Name)
	}
	return names
}

// view advances a snapshot's state machine the way a GET observes it and
// reports whether it still exists.
func (f *fakeAPI) view(vpsName string, s *fakeSnapshot) bool {
	if s.removing {
		list := f.snapshots[vpsName][:0]
		for _, o := range f.snapshots[vpsName] {
			if o != s {
				list = append(list, o)
			}
		}
		f.snapshots[vpsName] = list
		return false
	}
	if s.reverting > 0 {
		s.reverting--
		s.Status = "reverting"
		return true
	}
	if s.pending > 0 {
		s.pending--
		s.Status = vps.SnapshotStatusCreating
	} else {
		s.Status = vps.SnapshotStatusActive
	}
	return true
}

// serveSnapshots handles /vps/{name}/snapshots and /vps/{name}/snapshots/{snapshot}.
func (f *fakeAPI) serveSnapshots(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if len(parts) < 3 || parts[0] != "vps" || parts[2] != "snapshots" {
		return false
	}
	vpsName := parts[1]
	if f.servers[vpsName] == nil {
		notFound(w, "VPS '"+vpsName+"'")
		return true
	}
	switch {
	case len(parts) == 3 && r.Method == http.MethodGet:
		list := []vps.Snapshot{}
		for _, s := range append([]*fakeSnapshot(nil), f.snapshots[vpsName]...) {
			if f.view(vpsName, s) {
				list = append(list, s.labelled())
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"snapshots": list})
	case len(parts) == 3 && r.Method == http.MethodPost:
		var body struct {
			Description    string `json:"description"`
			ShouldStartVps bool   `json:"shouldStartVps"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
		f.nextID++
		f.snapshots[vpsName] = append(f.snapshots[vpsName], &fakeSnapshot{
			Snapshot: vps.Snapshot{
				Name: "snap" + strconv.Itoa(f.nextID), Description: body.Description, Status: vps.SnapshotStatusCreating,
				DateTimeCreate: "2026-12-15 12:00:" + strconv.Itoa(10+f.nextID), DiskSize: 157286400, OperatingSystem: "WindowsServer2025Standard",
			},
			pending: f.pollsToRun, startVps: body.ShouldStartVps,
		})
		w.WriteHeader(http.StatusCreated)
	case len(parts) == 4:
		var snap *fakeSnapshot
		for _, s := range f.snapshots[vpsName] {
			if s.Name == parts[3] {
				snap = s
			}
		}
		if snap == nil {
			notFound(w, "snapshot '"+parts[3]+"'")
			return true
		}
		switch r.Method {
		case http.MethodGet:
			if !f.view(vpsName, snap) {
				notFound(w, "snapshot '"+parts[3]+"'")
				return true
			}
			writeJSON(w, http.StatusOK, map[string]any{"snapshot": snap.labelled()})
		case http.MethodPatch:
			var body struct {
				DestinationVpsName string `json:"destinationVpsName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			dest := f.servers[body.DestinationVpsName]
			if dest == nil {
				notFound(w, "VPS '"+body.DestinationVpsName+"'")
				return true
			}
			f.restores = append(f.restores, vpsName+"/"+snap.Name+"->"+body.DestinationVpsName)
			if f.restoreFails {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "restore failed"})
				return true
			}
			snap.reverting = f.pollsToRun
			dest.OperatingSystem = snap.OperatingSystem
			f.pending[body.DestinationVpsName] = f.pollsToRun
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			snap.removing = true
			snap.Status = "deleting"
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return true
}

// labelled returns the snapshot as the live API reports it, with the
// operating system's display label instead of its install name.
func (s *fakeSnapshot) labelled() vps.Snapshot {
	c := s.Snapshot
	c.OperatingSystem = osLabel(c.OperatingSystem)
	return c
}
