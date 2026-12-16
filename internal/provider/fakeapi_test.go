// Copyright (c) Spine HQ
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/transip/gotransip/v6/domain"
	"github.com/transip/gotransip/v6/vps"

	"github.com/spinehq/terraform-provider-transip/internal/retry"
)

// fakeAPI is a small in-memory TransIP API used by unit tests that drive the
// provider through the Terraform CLI. Resources add handlers as they need
// them; unknown paths return 404 like the real API.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	vpss      map[string]bool
	firewalls map[string]vps.Firewall
	// servers holds full VPS objects for transip_vps tests. pollsToRun is
	// how many GETs a newly ordered or upgraded VPS stays "installing".
	servers    map[string]*vps.Vps
	upgrades   map[string][]string // product -> products it can upgrade to
	products   []string
	pollsToRun int
	pending    map[string]int
	ordered    []vps.Order
	cancelled  map[string]string
	nextID     int
	dns        map[string][]domain.DNSEntry
	sshKeys    map[int64]map[string]any
	// domains holds domain objects as JSON maps. domainPending counts GETs
	// a just-registered domain still returns 404 for. taken lists names
	// registered elsewhere.
	domains         map[string]map[string]any
	domainPending   map[string]int
	registered      []string
	domainCancelled map[string]string
	taken           map[string]bool
	nextKeyID       int64
	// snapshots holds each VPS's snapshots; see fakeapi_snapshots_test.go.
	snapshots map[string][]*fakeSnapshot
	restores  []string
	// restoreFails makes PATCH /vps/{name}/snapshots/{snapshot} answer 500.
	restoreFails bool
	calls        []string
	// failNext makes the next N write calls fail with this error message
	// and HTTP status, to exercise retries.
	failNext       int
	failStatus     int
	failMessage    string
	failedAttempts int
}

func newFakeAPI(t *testing.T, vpsNames ...string) *fakeAPI {
	t.Helper()
	f := &fakeAPI{
		t: t, vpss: map[string]bool{}, firewalls: map[string]vps.Firewall{},
		servers: map[string]*vps.Vps{}, dns: map[string][]domain.DNSEntry{}, sshKeys: map[int64]map[string]any{}, domains: map[string]map[string]any{}, domainPending: map[string]int{},
		domainCancelled: map[string]string{}, taken: map[string]bool{}, nextKeyID: 100, pending: map[string]int{}, cancelled: map[string]string{},
		products: []string{"vps-bladevps-x1", "vps-bladevps-x2", "vps-bladevps-x4"},
		upgrades: map[string][]string{
			"vps-bladevps-x1": {"vps-bladevps-x2", "vps-bladevps-x4"},
			"vps-bladevps-x2": {"vps-bladevps-x4"},
		},
		pollsToRun: 2, snapshots: map[string][]*fakeSnapshot{},
	}
	for _, n := range vpsNames {
		f.vpss[n] = true
		f.firewalls[n] = vps.Firewall{IsEnabled: false, RuleSet: []vps.FirewallRule{}}
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	// Keep retries fast in tests.
	old := retry.Default
	retry.Default = retry.Policy{Initial: 10 * time.Millisecond, Max: 50 * time.Millisecond, Multiplier: 2}
	t.Cleanup(func() { retry.Default = old })
	return f
}

func (f *fakeAPI) URL() string { return f.srv.URL }

//nolint:unparam // more VPS names arrive with the transip_vps tests.
func (f *fakeAPI) firewall(name string) vps.Firewall {
	f.mu.Lock()
	defer f.mu.Unlock()
	fw, ok := f.firewalls[name]
	if !ok {
		f.t.Errorf("fake API has no firewall for VPS %q", name)
	}
	return fw
}

func (f *fakeAPI) countCalls(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter, what string) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": what + " not found"})
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)

	if r.Method != http.MethodGet && f.failNext > 0 {
		f.failNext--
		f.failedAttempts++
		writeJSON(w, f.failStatus, map[string]string{"error": f.failMessage})
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if f.serveSnapshots(w, r, parts) || f.serveVps(w, r, parts) || f.serveDNS(w, r, parts) || f.serveSSHKeys(w, r, parts) || f.serveDomains(w, r, parts) {
		return
	}
	switch {
	case len(parts) == 3 && parts[0] == "vps" && parts[2] == "firewall":
		name := parts[1]
		if !f.vpss[name] {
			notFound(w, "VPS '"+name+"'")
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"vpsFirewall": f.firewalls[name]})
		case http.MethodPut:
			var body struct {
				Firewall vps.Firewall `json:"vpsFirewall"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if body.Firewall.RuleSet == nil {
				body.Firewall.RuleSet = []vps.FirewallRule{}
			}
			f.firewalls[name] = body.Firewall
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		notFound(w, r.URL.Path)
	}
}

func (f *fakeAPI) vpsObject(name string) *vps.Vps {
	v := f.servers[name]
	if n := f.pending[name]; n > 0 {
		f.pending[name] = n - 1
		v.Status = vps.VpsStatusInstalling
		v.IsLocked = true
	} else {
		v.Status = vps.VpsStatusRunning
		v.IsLocked = false
	}
	c := *v
	c.OperatingSystem = osLabel(c.OperatingSystem)
	return &c
}

// fakeOSLabels maps install names to the display labels the live API
// reports for existing VPSes and snapshots.
var fakeOSLabels = map[string]string{
	"ubuntu-24.04":              "Ubuntu 24.04 LTS",
	"debian-13":                 "Debian 13",
	"WindowsServer2025Standard": "Windows Server 2025 Standard",
}

// osLabel returns the label the live API reports for an install name.
func osLabel(name string) string {
	if l, ok := fakeOSLabels[name]; ok {
		return l
	}
	return name
}

// serveVps handles the endpoints transip_vps uses. It returns false for
// paths it does not own.
func (f *fakeAPI) serveVps(w http.ResponseWriter, r *http.Request, parts []string) bool {
	switch {
	case len(parts) == 3 && parts[0] == "vps" && parts[2] == "operating-systems" && r.Method == http.MethodGet:
		// Shaped like the live API: plain Windows reports installFields [],
		// the others leave it out.
		writeJSON(w, http.StatusOK, map[string]any{"operatingSystems": []map[string]any{
			{"name": "ubuntu-24.04", "description": "Ubuntu 24.04 LTS", "installFlavours": []string{"installer", "cloudinit"}},
			{"name": "debian-13", "description": "Debian 13", "installFlavours": []string{"installer", "preinstallable", "cloudinit"}},
			{"name": "WindowsServer2025Standard", "description": "Windows Server 2025 Standard", "installFlavours": []string{"preinstallable"}, "installFields": []string{}},
		}})

	case len(parts) == 1 && parts[0] == "products":
		var ps []map[string]any
		for i := len(f.products) - 1; i >= 0; i-- { // unsorted on purpose
			ps = append(ps, map[string]any{"name": f.products[i], "description": "VPS " + f.products[i], "recurringPrice": 1000 * (i + 1)})
		}
		addons := []map[string]any{{"name": "vps-addon-1-extra-cpu-core", "description": "1 CPU core", "price": 0, "recurringPrice": 500}}
		writeJSON(w, http.StatusOK, map[string]any{"products": map[string]any{"vps": ps, "vpsAddon": addons}})

	case len(parts) == 1 && parts[0] == "availability-zones":
		writeJSON(w, http.StatusOK, map[string]any{"availabilityZones": []map[string]any{
			{"name": "rtm0", "country": "nl", "isDefault": false},
			{"name": "ams0", "country": "nl", "isDefault": true},
		}})

	case len(parts) == 1 && parts[0] == "vps" && r.Method == http.MethodGet:
		list := []vps.Vps{}
		want := queryTags(r)
		for name := range f.servers {
			if v := f.vpsObject(name); hasAllTags(v.Tags, want) {
				list = append(list, *v)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"vpss": list})

	case len(parts) == 1 && parts[0] == "vps" && r.Method == http.MethodPost:
		var o vps.Order
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
		f.ordered = append(f.ordered, o)
		f.nextID++
		name := "spinehq-vps" + strconv.Itoa(f.nextID)
		f.servers[name] = &vps.Vps{
			Name: name, UUID: "uuid-" + name, Description: o.Description, ProductName: o.ProductName,
			OperatingSystem: o.OperatingSystem, AvailabilityZone: o.AvailabilityZone, CPUs: 1,
			DiskSize: 157286400, MemorySize: 2097152, IPAddress: "37.97.254." + strconv.Itoa(f.nextID),
			MacAddress: "52:54:00:00:00:0" + strconv.Itoa(f.nextID),
		}
		f.vpss[name] = true
		f.pending[name] = f.pollsToRun
		w.WriteHeader(http.StatusCreated)

	case len(parts) == 2 && parts[0] == "vps" && f.servers[parts[1]] != nil:
		name := parts[1]
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"vps": f.vpsObject(name)})
		case http.MethodPut:
			var body struct {
				Vps vps.Vps `json:"vps"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return true
			}
			v := f.servers[name]
			v.Description, v.Tags, v.IsCustomerLocked = body.Vps.Description, body.Vps.Tags, body.Vps.IsCustomerLocked
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			var body struct {
				EndTime string `json:"endTime"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.cancelled[name] = body.EndTime
			delete(f.servers, name)
			delete(f.vpss, name)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}

	case len(parts) == 3 && parts[0] == "vps" && parts[2] == "ip-addresses" && f.servers[parts[1]] != nil:
		writeJSON(w, http.StatusOK, map[string]any{"ipAddresses": []map[string]string{
			{"address": f.servers[parts[1]].IPAddress}, {"address": "2a01:7c8::" + strconv.Itoa(len(parts[1]))},
		}})

	case len(parts) == 3 && parts[0] == "vps" && parts[2] == "upgrades" && f.servers[parts[1]] != nil:
		v := f.servers[parts[1]]
		switch r.Method {
		case http.MethodGet:
			var ps []map[string]string
			for _, p := range f.upgrades[v.ProductName] {
				ps = append(ps, map[string]string{"name": p})
			}
			writeJSON(w, http.StatusOK, map[string]any{"upgrades": ps})
		case http.MethodPost:
			if v.IsCustomerLocked {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "VPS is customer locked"})
				return true
			}
			var body struct {
				ProductName string `json:"productName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !slices.Contains(f.upgrades[v.ProductName], body.ProductName) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "not an upgrade"})
				return true
			}
			v.ProductName = body.ProductName
			v.CPUs *= 2
			f.pending[parts[1]] = f.pollsToRun
			w.WriteHeader(http.StatusCreated)
		}

	default:
		return false
	}
	return true
}

// serveDNS handles /domains/{name}/dns for domains registered in f.dns.
func (f *fakeAPI) serveDNS(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if len(parts) != 3 || parts[0] != "domains" || parts[2] != "dns" {
		return false
	}
	name := parts[1]
	entries, ok := f.dns[name]
	if !ok {
		notFound(w, "Domain '"+name+"'")
		return true
	}
	var body struct {
		Entry domain.DNSEntry `json:"dnsEntry"`
	}
	if r.Method != http.MethodGet {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"dnsEntries": entries})
	case http.MethodPost:
		for _, e := range entries {
			if e.Name == body.Entry.Name && e.Type == body.Entry.Type && e.Content == body.Entry.Content {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Entry already exists"})
				return true
			}
		}
		f.dns[name] = append(entries, body.Entry)
		w.WriteHeader(http.StatusCreated)
	case http.MethodDelete:
		i := slices.Index(entries, body.Entry)
		if i < 0 {
			notFound(w, "DNS entry")
			return true
		}
		f.dns[name] = slices.Delete(slices.Clone(entries), i, i+1)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return true
}

// serveSSHKeys handles /ssh-keys and /ssh-keys/{id}. Like the real API, it
// stores the key as sent and returns no ID from POST.
func (f *fakeAPI) serveSSHKeys(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if parts[0] != "ssh-keys" || len(parts) > 2 {
		return false
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			ids := make([]int64, 0, len(f.sshKeys))
			for id := range f.sshKeys {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			all := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				all = append(all, f.sshKeys[id])
			}
			writeJSON(w, http.StatusOK, map[string]any{"sshKeys": all})
		case http.MethodPost:
			var body struct {
				SSHKey      string `json:"sshKey"`
				Description string `json:"description"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SSHKey == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid ssh key"})
				return true
			}
			f.nextKeyID++
			f.sshKeys[f.nextKeyID] = map[string]any{
				"id": f.nextKeyID, "key": body.SSHKey, "description": body.Description,
				"creationDate": "2026-12-15 12:00:00", "fingerprint": "bb:22:43:69:2b:0d:3e:16:58:91:27:8a:62:29:97:d1",
			}
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return true
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	k, ok := f.sshKeys[id]
	if err != nil || !ok {
		notFound(w, "SSH key")
		return true
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"sshKey": k})
	case http.MethodPut:
		var body struct {
			Description string `json:"description"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
		k["description"] = body.Description
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		delete(f.sshKeys, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return true
}

// addDomain puts an existing domain in the fake account.
func (f *fakeAPI) addDomain(name string, tags ...string) {
	if tags == nil {
		tags = []string{}
	}
	f.domains[name] = map[string]any{
		"name": name, "tags": tags, "authCode": "AUTH-" + name, "isTransferLocked": false, "isWhitelabel": false,
		"isDnsOnly": false, "registrationDate": "2026-12-15", "renewalDate": "2027-12-15", "status": "registered",
	}
}

// serveDomains handles /domain-availability/{name}, POST /domains and
// /domains/{name}.
func (f *fakeAPI) serveDomains(w http.ResponseWriter, r *http.Request, parts []string) bool {
	switch {
	case len(parts) == 2 && parts[0] == "domain-availability":
		name, status := parts[1], "free"
		switch {
		case f.domains[name] != nil:
			status = "inyouraccount"
		case f.taken[name]:
			status = "notfree"
		}
		writeJSON(w, http.StatusOK, map[string]any{"availability": map[string]any{"domainName": name, "status": status, "actions": []string{}}})
		return true
	case len(parts) == 1 && parts[0] == "domains" && r.Method == http.MethodGet:
		want := queryTags(r)
		list := []map[string]any{}
		for _, d := range f.domains {
			if tags, _ := d["tags"].([]string); hasAllTags(tags, want) {
				list = append(list, d)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"domains": list})
		return true
	case len(parts) == 3 && parts[0] == "domains" && parts[2] == "nameservers" && f.domains[parts[1]] != nil:
		writeJSON(w, http.StatusOK, map[string]any{"nameservers": []map[string]any{
			{"hostname": "ns0.transip.net"}, {"hostname": "ns1." + parts[1], "ipv4": "192.0.2.53", "ipv6": "2001:db8::53"},
		}})
		return true
	case len(parts) == 1 && parts[0] == "domains" && r.Method == http.MethodPost:
		var body struct {
			DomainName string `json:"domainName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
		if f.domains[body.DomainName] != nil || f.taken[body.DomainName] {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "domain not available"})
			return true
		}
		f.registered = append(f.registered, body.DomainName)
		f.addDomain(body.DomainName)
		f.domainPending[body.DomainName] = f.pollsToRun
		w.WriteHeader(http.StatusCreated)
		return true
	case len(parts) == 2 && parts[0] == "domains":
	default:
		return false
	}

	name := parts[1]
	d := f.domains[name]
	if d == nil || (r.Method == http.MethodGet && f.domainPending[name] > 0) {
		if d != nil {
			f.domainPending[name]--
		}
		notFound(w, "Domain '"+name+"'")
		return true
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"domain": d})
	case http.MethodPut:
		var body struct {
			Domain struct {
				Tags             []string `json:"tags"`
				IsTransferLocked bool     `json:"isTransferLocked"`
			} `json:"domain"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Domain.Tags == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tags must be a list"})
			return true
		}
		d["tags"], d["isTransferLocked"] = body.Domain.Tags, body.Domain.IsTransferLocked
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		var body struct {
			EndTime string `json:"endTime"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
		f.domainCancelled[name] = body.EndTime
		d["cancellationStatus"] = "cancelled"
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return true
}

// queryTags reads ?tags=a,b or ?tags=a&tags=b.
func queryTags(r *http.Request) []string {
	var tags []string
	for _, v := range r.URL.Query()["tags"] {
		for t := range strings.SplitSeq(v, ",") {
			if t != "" {
				tags = append(tags, t)
			}
		}
	}
	return tags
}

func hasAllTags(have, want []string) bool {
	for _, t := range want {
		if !slices.Contains(have, t) {
			return false
		}
	}
	return true
}
