package contract

import (
	"encoding/json"
	"fmt"
	"net/url"
)

// Probes is the standard read-only sweep: one call to each list endpoint that
// needs nothing but a key, then single-record lookups using IDs those calls
// returned. Every probe is a GET; nothing here changes the account.
func Probes() []Probe {
	limit := func(n int) url.Values { return url.Values{"limit": {fmt.Sprint(n)}} }
	return []Probe{
		{Operation: "getCurrentUser", Path: "/users/me/"},
		{Operation: "listOrganizations", Path: "/organizations", Learn: firstID("orgId")},
		{Operation: "getOrganization", Path: "/organizations/{orgId}"},
		{Operation: "getBalanceDataForOrg", Path: "/organizations/{orgId}/balance/"},
		{Operation: "getDevices", Path: "/devices", Query: limit(3), Learn: firstID("deviceId")},
		{Operation: "getDevice", Path: "/devices/{deviceId}"},
		{Operation: "getDeviceCount", Path: "/devices/count"},
		{Operation: "getDeviceTags", Path: "/devices/tags"},
		// Answers an undocumented 400 "Invalid device" on an account with no
		// SIMs (observed 2026-12-01), so it only runs when there is one.
		{Operation: "getDeviceLocations", Path: "/devices/locations", Query: limit(3), Needs: []string{"deviceId"}},
		{Operation: "getPlans", Path: "/plans", Learn: firstID("planId")},
		{Operation: "getPlan", Path: "/plans/{planId}"},
		{Operation: "getRecentUsage", Path: "/usage/data/", Query: limit(3)},
		{Operation: "getSMSUsage", Path: "/usage/sms/", Query: limit(3)},
		{Operation: "listCsrData", Path: "/csr/data", Query: limit(3)},
		{Operation: "listCsrTags", Path: "/csr/tags"},
		{Operation: "listAsyncChangeRequests", Path: "/asyncchangerequests", Query: limit(3)},
		{Operation: "listTunnelKeys", Path: "/tunnelkeys/"},
	}
}

// firstID learns the id of the first record in a list response, unless the
// value is already known (an org set with HOLOGRAM_ORGID wins over whichever
// organization the API happens to list first).
func firstID(name string) func(any, map[string]string) {
	return func(data any, into map[string]string) {
		if _, set := into[name]; set {
			return
		}
		list, ok := data.([]any)
		if !ok || len(list) == 0 {
			return
		}
		rec, ok := list[0].(map[string]any)
		if !ok {
			return
		}
		switch id := rec["id"].(type) {
		case json.Number:
			into[name] = id.String()
		case string:
			into[name] = id
		case float64:
			into[name] = fmt.Sprint(int64(id))
		}
	}
}
