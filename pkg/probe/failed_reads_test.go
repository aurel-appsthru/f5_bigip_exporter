package probe

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// fakeClient maps request paths to JSON responses. Any other path fails.
type fakeClient map[string]string

func (f fakeClient) Get(path string, obj any) error {
	response, ok := f[path]
	if !ok {
		return fmt.Errorf("response code was 404, expected 200, (path: %q)", path)
	}
	return json.Unmarshal([]byte(response), obj)
}

// sortedLabels returns the values of a label of a metric.
func sortedLabels(t *testing.T, metrics []prometheus.Metric, metric, label string) []string {
	t.Helper()
	values := []string{}
	for _, m := range metrics {
		if !strings.Contains(m.Desc().String(), `"`+metric+`"`) {
			continue
		}
		var pb dto.Metric
		if err := m.Write(&pb); err != nil {
			t.Fatal(err)
		}
		for _, l := range pb.GetLabel() {
			if l.GetName() == label {
				values = append(values, l.GetValue())
			}
		}
	}
	slices.Sort(values)
	return values
}

func TestVirtualServerStatsFailure(t *testing.T) {
	const stats = `{"entries": {"stats": {"nestedStats": {"entries": {}}}}}`
	client := fakeClient{
		"/mgmt/tm/ltm/virtual": `{"items": [
			{"name": "vs1", "partition": "Common", "selfLink": "https://localhost/mgmt/tm/ltm/virtual/~Common~vs1?ver=17.1.0"},
			{"name": "vs2", "partition": "Common", "selfLink": "https://localhost/mgmt/tm/ltm/virtual/~Common~vs2?ver=17.1.0"}
		]}`,
		"/mgmt/tm/ltm/virtual/~Common~vs1/stats": stats,
	}

	metrics, ok := GetVirtualServersProbe(client, "target")
	if ok {
		t.Error("probe succeeded although the stats of vs2 could not be read")
	}
	if got := sortedLabels(t, metrics, "bigip_virtual_server_requests_total", "vs_name"); !slices.Equal(got, []string{"vs1"}) {
		t.Errorf("got virtual servers %v, want [vs1]", got)
	}

	client["/mgmt/tm/ltm/virtual/~Common~vs2/stats"] = stats
	metrics, ok = GetVirtualServersProbe(client, "target")
	if !ok {
		t.Error("probe failed although all stats could be read")
	}
	if got := sortedLabels(t, metrics, "bigip_virtual_server_requests_total", "vs_name"); !slices.Equal(got, []string{"vs1", "vs2"}) {
		t.Errorf("got virtual servers %v, want [vs1 vs2]", got)
	}
}

func TestPoolMembersFailure(t *testing.T) {
	const members = `{"items": [{"name": "member:80", "state": "up", "session": "monitor-enabled"}]}`
	client := fakeClient{
		"/mgmt/tm/ltm/pool/stats": `{"entries": {
			"1": {"nestedStats": {"entries": {"tmName": {"description": "/Common/pool1"}}}},
			"2": {"nestedStats": {"entries": {"tmName": {"description": "/Common/pool2"}}}}
		}}`,
		"/mgmt/tm/ltm/pool/~Common~pool1/members": members,
	}

	metrics, ok := GetPoolProbe(client, "target")
	if ok {
		t.Error("probe succeeded although the members of pool2 could not be read")
	}
	if got := sortedLabels(t, metrics, "bigip_pool_member_state", "pool"); !slices.Equal(got, []string{"pool1"}) {
		t.Errorf("got members of pools %v, want [pool1]", got)
	}
	if got := sortedLabels(t, metrics, "bigip_pool_requests_total", "pool"); !slices.Equal(got, []string{"pool1", "pool2"}) {
		t.Errorf("got pools %v, want [pool1 pool2]", got)
	}

	client["/mgmt/tm/ltm/pool/~Common~pool2/members"] = members
	if _, ok = GetPoolProbe(client, "target"); !ok {
		t.Error("probe failed although all members could be read")
	}
}

func TestPoolMembersPath(t *testing.T) {
	for tmName, want := range map[string]string{
		"/Common/pool":         "/mgmt/tm/ltm/pool/~Common~pool/members",
		"/Common/app.app/pool": "/mgmt/tm/ltm/pool/~Common~app.app~pool/members",
		"pool":                 "/mgmt/tm/ltm/pool/~Common~pool/members",
	} {
		if got := poolMembersPath(tmName); got != want {
			t.Errorf("poolMembersPath(%q) = %q, want %q", tmName, got, want)
		}
	}
}
