package vpcvpnconnections

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"terraform-provider-gpcn/internal/client"
	"terraform-provider-gpcn/internal/testutil"
	"terraform-provider-gpcn/internal/vpcvpngateways"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	testVpcID  = "11111111-1111-4111-8111-111111111111"
	testConnID = "33333333-3333-4333-8333-333333333333"
	testPsk    = "Tr0ub4dor&3-horse-staple"
	testPskTwo = "Zx9!correct-battery-wire"
)

func ptr(value string) *string { return &value }

func cidrs(values ...string) types.Set {
	elements := make([]attr.Value, 0, len(values))
	for _, value := range values {
		elements = append(elements, types.StringValue(value))
	}
	return types.SetValueMust(types.StringType, elements)
}

func baseModel() ResourceModel {
	return ResourceModel{
		ID: types.StringValue(testConnID), VpcID: types.StringValue(testVpcID), VpnGatewayID: types.StringValue("gw"),
		Name: types.StringValue("branch-office"), Description: types.StringValue(""),
		PeerAddress: types.StringValue("203.0.113.10"), PeerCidrs: cidrs("192.168.10.0/24"),
		Psk: types.StringNull(), PskWo: types.StringNull(), PskWoVersion: types.Int64Value(1),
		IkeVersion: types.StringValue("v2"), Encryption: types.StringValue("aes256"), Integrity: types.StringValue("sha256"),
		DhGroup: types.Int64Value(14), PfsGroup: types.Int64Value(14),
		IkeLifetimeSeconds: types.Int64Value(28800), IpsecLifetimeSeconds: types.Int64Value(3600), Dpd: types.BoolValue(true),
	}
}

func sortedKeys(body map[string]any) []string {
	keys := make([]string, 0, len(body))
	for key := range body {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestVpcVpnConnectionUnitBuildUpdateBodyEachAttributeAlone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*ResourceModel)
		key    string
		value  any
	}{
		{"name", func(m *ResourceModel) { m.Name = types.StringValue("renamed") }, "name", "renamed"},
		{"description set", func(m *ResourceModel) { m.Description = types.StringValue("Chicago") }, "description", "Chicago"},
		{"peer_address", func(m *ResourceModel) { m.PeerAddress = types.StringValue("203.0.113.11") }, "peerAddress", "203.0.113.11"},
		{"peer_cidrs", func(m *ResourceModel) { m.PeerCidrs = cidrs("192.168.20.0/24", "192.168.10.0/24") }, "peerCidrs", []string{"192.168.10.0/24", "192.168.20.0/24"}},
		{"ike_version", func(m *ResourceModel) { m.IkeVersion = types.StringValue("v1") }, "ikeVersion", "v1"},
		{"encryption", func(m *ResourceModel) { m.Encryption = types.StringValue("aes128") }, "encryption", "aes128"},
		{"integrity", func(m *ResourceModel) { m.Integrity = types.StringValue("sha512") }, "integrity", "sha512"},
		{"dh_group", func(m *ResourceModel) { m.DhGroup = types.Int64Value(5) }, "dhGroup", int64(5)},
		{"pfs_group", func(m *ResourceModel) { m.PfsGroup = types.Int64Value(2) }, "pfsGroup", int64(2)},
		{"ike_lifetime_seconds", func(m *ResourceModel) { m.IkeLifetimeSeconds = types.Int64Value(60) }, "ikeLifetimeSeconds", int64(60)},
		{"ipsec_lifetime_seconds", func(m *ResourceModel) { m.IpsecLifetimeSeconds = types.Int64Value(86400) }, "ipsecLifetimeSeconds", int64(86400)},
		{"dpd", func(m *ResourceModel) { m.Dpd = types.BoolValue(false) }, "dpd", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, plan := baseModel(), baseModel()
			tc.mutate(&plan)

			body, diags := BuildUpdateBody(context.Background(), plan, state, "", false)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if got := sortedKeys(body); !reflect.DeepEqual(got, []string{tc.key}) {
				t.Fatalf("Expected only %s, got %v", tc.key, got)
			}
			if !reflect.DeepEqual(body[tc.key], tc.value) {
				t.Errorf("Expected %s = %#v, got %#v", tc.key, tc.value, body[tc.key])
			}
		})
	}
}

func TestVpcVpnConnectionUnitBuildUpdateBodyClearedDescriptionSendsNull(t *testing.T) {
	t.Parallel()
	state, plan := baseModel(), baseModel()
	state.Description = types.StringValue("Chicago")

	body, _ := BuildUpdateBody(context.Background(), plan, state, "", false)

	value, found := body["description"]
	if len(body) != 1 || !found || value != nil {
		t.Errorf("Expected description null alone, got %#v", body)
	}
}

func TestVpcVpnConnectionUnitBuildUpdateBodyPskRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		state   func(*ResourceModel)
		plan    func(*ResourceModel)
		pskWo   string
		wantPsk any
	}{
		{"psk changed", func(m *ResourceModel) { m.Psk = types.StringValue(testPsk) }, func(m *ResourceModel) { m.Psk = types.StringValue(testPskTwo) }, "", testPskTwo},
		{"psk unchanged", func(m *ResourceModel) { m.Psk = types.StringValue(testPsk) }, func(m *ResourceModel) { m.Psk = types.StringValue(testPsk) }, "", nil},
		{"psk_wo_version raised", func(*ResourceModel) {}, func(m *ResourceModel) { m.PskWoVersion = types.Int64Value(2) }, testPskTwo, testPskTwo},
		{"psk_wo value changed, version same", func(*ResourceModel) {}, func(*ResourceModel) {}, testPskTwo, nil},
		{"psk_wo_version raised, no psk_wo value", func(*ResourceModel) {}, func(m *ResourceModel) { m.PskWoVersion = types.Int64Value(2) }, "", nil},
		{"switch from psk to psk_wo", func(m *ResourceModel) { m.Psk = types.StringValue(testPsk); m.PskWoVersion = types.Int64Null() }, func(m *ResourceModel) { m.Psk = types.StringNull(); m.PskWoVersion = types.Int64Value(1) }, testPskTwo, testPskTwo},
		{"switch from psk_wo to psk", func(*ResourceModel) {}, func(m *ResourceModel) { m.Psk = types.StringValue(testPsk); m.PskWoVersion = types.Int64Null() }, "", testPsk},
		{"import then first apply with psk", func(m *ResourceModel) { m.PskWoVersion = types.Int64Null() }, func(m *ResourceModel) { m.Psk = types.StringValue(testPsk); m.PskWoVersion = types.Int64Null() }, "", testPsk},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, plan := baseModel(), baseModel()
			tc.state(&state)
			tc.plan(&plan)

			body, _ := BuildUpdateBody(context.Background(), plan, state, tc.pskWo, false)

			if tc.wantPsk == nil {
				if len(body) != 0 {
					t.Fatalf("Expected no PUT body, got %v", sortedKeys(body))
				}
				return
			}
			if got := sortedKeys(body); !reflect.DeepEqual(got, []string{"psk"}) {
				t.Fatalf("Expected only psk, got %v", got)
			}
			if body["psk"] != tc.wantPsk {
				t.Errorf("Expected psk %q, got %q", tc.wantPsk, body["psk"])
			}
		})
	}
}

func TestVpcVpnConnectionUnitBuildUpdateBodyNothingChangedIsEmpty(t *testing.T) {
	t.Parallel()
	body, diags := BuildUpdateBody(context.Background(), baseModel(), baseModel(), "", false)
	if diags.HasError() || len(body) != 0 {
		t.Errorf("Expected an empty body, got %v (%v)", body, diags)
	}
}

func TestVpcVpnConnectionUnitBuildCreateBodyCarriesEveryKey(t *testing.T) {
	t.Parallel()
	plan := baseModel()
	plan.PeerCidrs = cidrs("192.168.20.0/24", "192.168.10.0/24")

	body, _ := BuildCreateBody(context.Background(), plan, testPsk)

	want := []string{"dhGroup", "dpd", "encryption", "ikeLifetimeSeconds", "ikeVersion", "integrity", "ipsecLifetimeSeconds", "name", "peerAddress", "peerCidrs", "pfsGroup", "psk"}
	if got := sortedKeys(body); !reflect.DeepEqual(got, want) {
		t.Errorf("Expected keys %v, got %v", want, got)
	}
	if body["psk"] != testPsk {
		t.Errorf("Expected psk_wo as psk, got %v", body["psk"])
	}
	if !reflect.DeepEqual(body["peerCidrs"], []string{"192.168.10.0/24", "192.168.20.0/24"}) {
		t.Errorf("Expected sorted peerCidrs, got %v", body["peerCidrs"])
	}

	plan.Description = types.StringValue("Chicago")
	plan.Psk = types.StringValue(testPskTwo)
	body, _ = BuildCreateBody(context.Background(), plan, "")
	if body["description"] != "Chicago" || body["psk"] != testPskTwo {
		t.Errorf("Expected the description and psk, got %v", body)
	}
}

func TestVpcVpnConnectionUnitMapConnectionToModel(t *testing.T) {
	t.Parallel()
	response := &ApiVpnConnectionDetail{
		ApiVpnConnection: ApiVpnConnection{
			ID: testConnID, Name: "api-name", Description: ptr("api description"), State: StateConnected,
			GatewayKind: "appliance", LocalEndpointAddress: ptr("198.51.100.7"), PeerAddress: "203.0.113.99",
			PeerCidrs: []string{"10.9.0.0/16"}, IkeVersion: "v1", Encryption: "aes128", Integrity: "sha512",
			DhGroup: 5, PfsGroup: 2, IkeLifetimeSeconds: 60, IpsecLifetimeSeconds: 120, Dpd: false, DesiredApplied: false,
		},
		ParameterSheet: ApiParameterSheet{LocalNetworks: []string{"10.121.1.0/24"}},
	}
	prior := baseModel()
	prior.Psk = types.StringValue(testPsk)
	prior.PskWo = types.StringValue("leftover")

	t.Run("read refreshes the stored attributes", func(t *testing.T) {
		t.Parallel()
		model, diags := MapConnectionToModel(context.Background(), response, prior, true)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		checks := map[string][2]any{
			"name":                   {model.Name.ValueString(), "api-name"},
			"description":            {model.Description.ValueString(), "api description"},
			"peer_address":           {model.PeerAddress.ValueString(), "203.0.113.99"},
			"ike_version":            {model.IkeVersion.ValueString(), "v1"},
			"encryption":             {model.Encryption.ValueString(), "aes128"},
			"integrity":              {model.Integrity.ValueString(), "sha512"},
			"dh_group":               {model.DhGroup.ValueInt64(), int64(5)},
			"pfs_group":              {model.PfsGroup.ValueInt64(), int64(2)},
			"ike_lifetime_seconds":   {model.IkeLifetimeSeconds.ValueInt64(), int64(60)},
			"ipsec_lifetime_seconds": {model.IpsecLifetimeSeconds.ValueInt64(), int64(120)},
			"dpd":                    {model.Dpd.ValueBool(), false},
			"state":                  {model.State.ValueString(), "connected"},
			"desired_applied":        {model.DesiredApplied.ValueBool(), false},
			"gateway_kind":           {model.GatewayKind.ValueString(), "appliance"},
			"local_endpoint_address": {model.LocalEndpointAddress.ValueString(), "198.51.100.7"},
		}
		for attribute, pair := range checks {
			if pair[0] != pair[1] {
				t.Errorf("%s: expected %v, got %v", attribute, pair[1], pair[0])
			}
		}
		if !model.PeerCidrs.Equal(cidrs("10.9.0.0/16")) {
			t.Errorf("Expected the API peer_cidrs, got %v", model.PeerCidrs)
		}
		if !model.FailureReason.IsNull() {
			t.Errorf("Expected a null failure_reason, got %v", model.FailureReason)
		}
		if got := model.LocalNetworks.Elements(); len(got) != 1 || got[0].String() != `"10.121.1.0/24"` {
			t.Errorf("Expected the parameter sheet networks, got %v", got)
		}
		if model.Psk.ValueString() != testPsk || !model.PskWoVersion.Equal(types.Int64Value(1)) {
			t.Errorf("Expected psk and psk_wo_version to keep their values, got %v and %v", model.Psk, model.PskWoVersion)
		}
		if !model.PskWo.IsNull() {
			t.Errorf("Expected a null psk_wo, got %v", model.PskWo)
		}
	})

	t.Run("create and update keep the planned stored attributes", func(t *testing.T) {
		t.Parallel()
		model, _ := MapConnectionToModel(context.Background(), response, prior, false)
		if model.Name.ValueString() != "branch-office" || model.PeerAddress.ValueString() != "203.0.113.10" || !model.PeerCidrs.Equal(prior.PeerCidrs) {
			t.Errorf("Expected the planned values, got %v %v %v", model.Name, model.PeerAddress, model.PeerCidrs)
		}
		if model.State.ValueString() != "connected" || model.GatewayKind.ValueString() != "appliance" {
			t.Errorf("Expected the computed attributes from the API, got %v %v", model.State, model.GatewayKind)
		}
	})

	t.Run("a null description reads as empty", func(t *testing.T) {
		t.Parallel()
		nullDescription := *response
		nullDescription.Description = nil
		model, _ := MapConnectionToModel(context.Background(), &nullDescription, prior, true)
		if model.Description.IsNull() || model.Description.ValueString() != "" {
			t.Errorf("Expected an empty description, got %v", model.Description)
		}
	})

	t.Run("a missing parameter sheet reads as an empty list", func(t *testing.T) {
		t.Parallel()
		bare := *response
		bare.ParameterSheet = ApiParameterSheet{}
		model, _ := MapConnectionToModel(context.Background(), &bare, prior, true)
		if model.LocalNetworks.IsNull() || len(model.LocalNetworks.Elements()) != 0 {
			t.Errorf("Expected an empty known list, got %v", model.LocalNetworks)
		}
	})
}

func runStringValidator(v validator.String, value types.String) (summary, detail string, failed bool) {
	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("psk"), ConfigValue: value}, resp)
	if !resp.Diagnostics.HasError() {
		return "", "", false
	}
	return resp.Diagnostics[0].Summary(), resp.Diagnostics[0].Detail(), true
}

func TestVpcVpnConnectionUnitPskValidator(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value string
		ok    bool
	}{
		{"16 chars", strings.Repeat("a", 16), true},
		{"64 chars", strings.Repeat("a", 64), true},
		{"15 chars", strings.Repeat("a", 15), false},
		{"65 chars", strings.Repeat("a", 65), false},
		{"empty", "", false},
		{"space", "aaaaaaaa aaaaaaaa", false},
		{"double quote", `aaaaaaaa"aaaaaaaa`, false},
		{"backslash", `aaaaaaaa\aaaaaaaa`, false},
		{"tilde and bang", "!aaaaaaaaaaaaaa~", true},
		{"single quote and hash", "#'aaaaaaaaaaaaaa", true},
		{"slash and bracket", "/]aaaaaaaaaaaaa[", true},
		{"control character", "aaaaaaaa\x1faaaaaaaa", false},
		{"non-ASCII", "aaaaaaaaéaaaaaaaa", false},
		{"newline", "aaaaaaaa\naaaaaaaa", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			summary, detail, failed := runStringValidator(PskValidator{Attribute: "psk"}, types.StringValue(tc.value))
			if failed == tc.ok {
				t.Fatalf("Expected ok=%v for %q, got failed=%v", tc.ok, tc.value, failed)
			}
			if failed {
				const want = "psk must be 16–64 printable ASCII characters with no spaces, double quotes or backslashes"
				if detail != want || summary != "Invalid pre-shared key" {
					t.Errorf("Expected %q / %q, got %q / %q", "Invalid pre-shared key", want, summary, detail)
				}
				if tc.value != "" && strings.Contains(detail+summary, tc.value) {
					t.Errorf("Expected the diagnostic to omit the key")
				}
			}
		})
	}
}

func TestVpcVpnConnectionUnitNamePattern(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"a": true, "branch-office": true, "Branch Office 2": true, "a.b-c": true, "A1": true,
		"-a": false, "a-": false, " a": false, "a ": false, "a_b": false, "a/b": false, "": false, ".a": false,
	}
	for name, want := range cases {
		if got := NamePattern.MatchString(name); got != want {
			t.Errorf("name %q: expected %v, got %v", name, want, got)
		}
	}
}

func TestVpcVpnConnectionUnitMultipleOfValidator(t *testing.T) {
	t.Parallel()
	v := MultipleOfValidator{Attribute: "ike_lifetime_seconds", Step: LifetimeStep}
	for value, ok := range map[int64]bool{60: true, 120: true, 28800: true, 86400: true, 61: false, 90: false, 3599: false} {
		resp := &validator.Int64Response{}
		v.ValidateInt64(context.Background(), validator.Int64Request{Path: path.Root("x"), ConfigValue: types.Int64Value(value)}, resp)
		if resp.Diagnostics.HasError() == ok {
			t.Errorf("value %d: expected ok=%v, got diagnostics %v", value, ok, resp.Diagnostics)
		}
	}
	resp := &validator.Int64Response{}
	v.ValidateInt64(context.Background(), validator.Int64Request{ConfigValue: types.Int64Unknown()}, resp)
	v.ValidateInt64(context.Background(), validator.Int64Request{ConfigValue: types.Int64Null()}, resp)
	if resp.Diagnostics.HasError() {
		t.Errorf("Expected null and unknown to pass, got %v", resp.Diagnostics)
	}
}

func TestVpcVpnConnectionUnitUtf16LengthAtMostValidator(t *testing.T) {
	t.Parallel()
	v := Utf16LengthAtMostValidator{Attribute: "description", Max: DescriptionMax}
	for name, test := range map[string]struct {
		value string
		ok    bool
	}{
		"300 accented letters, 300 units": {strings.Repeat("é", 300), true},
		"500 ASCII letters":               {strings.Repeat("a", DescriptionMax), true},
		"501 ASCII letters":               {strings.Repeat("a", DescriptionMax+1), false},
		"250 emoji, 500 units":            {strings.Repeat("😀", 250), true},
		"251 emoji, 502 units":            {strings.Repeat("😀", 251), false},
	} {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("description"), ConfigValue: types.StringValue(test.value)}, resp)
		if resp.Diagnostics.HasError() == test.ok {
			t.Errorf("%s: expected ok=%v, got diagnostics %v", name, test.ok, resp.Diagnostics)
		}
	}

	resp := &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{Path: path.Root("description"), ConfigValue: types.StringValue(strings.Repeat("😀", 251))}, resp)
	const want = "Attribute description must be at most 500 characters (counted in UTF-16 code units), got: 502"
	if resp.Diagnostics.HasError() && resp.Diagnostics.Errors()[0].Detail() != want {
		t.Errorf("Expected the detail %q, got %q", want, resp.Diagnostics.Errors()[0].Detail())
	}

	resp = &validator.StringResponse{}
	v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringUnknown()}, resp)
	v.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringNull()}, resp)
	if resp.Diagnostics.HasError() {
		t.Errorf("Expected null and unknown to pass, got %v", resp.Diagnostics)
	}
}

func apiServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *client.GpcnClient {
	t.Helper()
	_, gpcnClient := testutil.SetupMockServerWithRealTransport(testutil.MockServerConfig{T: t, Handler: handler})
	return gpcnClient
}

func TestVpcVpnConnectionUnitGetVpnConnectionMapsNotFoundToSentinel(t *testing.T) {
	t.Parallel()
	gpcnClient := apiServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"success":false,"message":"VPN connection not found","error":{"code":"Resource Not Found","statusCode":404,"details":null}}`)
	})

	_, err := GetVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID)
	if !errors.Is(err, ErrVpnConnectionNotFound) {
		t.Fatalf("Expected ErrVpnConnectionNotFound, got %v", err)
	}
	if !client.IsNotFound(err) {
		t.Errorf("Expected the API error to stay in the chain, got %v", err)
	}
}

func TestVpcVpnConnectionUnitGetVpnConnectionReadsParameterSheet(t *testing.T) {
	t.Parallel()
	gpcnClient := apiServer(t, func(w http.ResponseWriter, _ *http.Request) {
		testutil.WriteJSONResponse(w, map[string]any{"success": true, "message": "", "meta": nil, "data": map[string]any{
			"id": testConnID, "name": "x", "state": "connected", "peerCidrs": []string{"10.9.0.0/16"}, "dhGroup": 14,
			"description": nil, "failureReason": nil,
			"parameterSheet": map[string]any{"localNetworks": []string{"10.121.1.0/24"}, "dhGroup": 14},
		}})
	})

	detail, err := GetVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(detail.ParameterSheet.LocalNetworks, []string{"10.121.1.0/24"}) || detail.DhGroup != 14 || detail.Description != nil {
		t.Errorf("Unexpected detail %+v", detail)
	}
}

func TestVpcVpnConnectionUnitCreateVpnConnectionReturnsIDWhenTheJobFails(t *testing.T) {
	t.Parallel()
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/resource/vpcs/"+testVpcID+"/vpn-connections":
			testutil.HandleCreateJobResponseWithResource(w, "job-1", map[string]any{"id": testConnID})
		case r.URL.Path == "/v1/resource/jobs/":
			testutil.HandleJobOutcomeResponse(w, "job-1", "", "failed", "boom")
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	})

	id, _, err := CreateVpnConnection(gpcnClient, context.Background(), testVpcID, map[string]any{"name": "x"})
	if id != testConnID {
		t.Errorf("Expected the connection ID with the failed job, got %q", id)
	}
	if !errors.Is(err, client.ErrJobFailed) {
		t.Errorf("Expected a failed-job error, got %v", err)
	}
}

func TestVpcVpnConnectionUnitCreateVpnConnectionRefusalKeepsMessageAndReturnsNoID(t *testing.T) {
	t.Parallel()
	const message = "A VPN connection to 203.0.113.10 already exists on this VPC (other)."
	gpcnClient := apiServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, `{"success":false,"message":%q,"error":{"code":"Duplicate Resource","statusCode":409,"details":null}}`, message)
	})

	id, rowMayExist, err := CreateVpnConnection(gpcnClient, context.Background(), testVpcID, map[string]any{"name": "x"})
	if id != "" || rowMayExist {
		t.Errorf("Expected no ID and no row for a refused POST, got %q and %v", id, rowMayExist)
	}
	if detail := vpcvpngateways.ErrorDetail(err); detail != message {
		t.Errorf("Expected %q, got %q", message, detail)
	}
}

func TestVpcVpnConnectionUnitUpdateVpnConnectionSendsOnlyTheBodyItGets(t *testing.T) {
	t.Parallel()
	var putBody map[string]any
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/resource/vpcs/"+testVpcID+"/vpn-connections/"+testConnID:
			putBody = testutil.ReadRequestBody(r)
			testutil.HandleCreateJobResponse(w, "job-1")
		case r.URL.Path == "/v1/resource/jobs/":
			testutil.HandleJobResponse(w, "job-1", testConnID, true)
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	})

	if accepted, err := UpdateVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, map[string]any{"description": nil}); err != nil || !accepted {
		t.Fatalf("accepted = %v, err = %v; want true, nil", accepted, err)
	}
	if value, found := putBody["description"]; len(putBody) != 1 || !found || value != nil {
		t.Errorf("Expected a body of description null, got %v", putBody)
	}
}

func TestVpcVpnConnectionUnitDeleteVpnConnectionStateConflictKeepsMessage(t *testing.T) {
	t.Parallel()
	const message = "The VPN connection is still being created; wait for it to finish."
	gpcnClient := apiServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, `{"success":false,"message":%q,"error":{"code":"VPN_STATE_CONFLICT","statusCode":409,"details":{"state":"creating","verb":"delete","failureReason":null}}}`, message)
	})

	err := DeleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID)
	if code, got := vpcvpngateways.ParseAPIError(err); code != "VPN_STATE_CONFLICT" || got != message {
		t.Errorf("Expected VPN_STATE_CONFLICT and the message, got %q and %q", code, got)
	}
}

func TestVpcVpnConnectionUnitDeleteVpnConnectionNotFoundIsReadable(t *testing.T) {
	t.Parallel()
	gpcnClient := apiServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"success":false,"message":"VPN connection not found","error":{"code":"Resource Not Found","statusCode":404,"details":null}}`)
	})

	if err := DeleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID); !client.IsNotFound(err) {
		t.Errorf("Expected a not-found error, got %v", err)
	}
}

func TestVpcVpnConnectionUnitCreateVpnConnection5xxReportsAMaybeRow(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `{"success":false,"message":"bad gateway"}`)
	})

	id, rowMayExist, err := CreateVpnConnection(gpcnClient, context.Background(), testVpcID, map[string]any{"name": "x"})
	if err == nil || id != "" || !rowMayExist {
		t.Errorf("Expected an error, no ID and a maybe-row, got %q, %v, %v", id, rowMayExist, err)
	}
	if got := posts.Load(); got != 1 {
		t.Errorf("Expected the POST once, got %d", got)
	}
}

func TestVpcVpnConnectionUnitFindVpnConnectionByNameReadsEveryPage(t *testing.T) {
	t.Parallel()
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/resource/vpcs/"+testVpcID+"/vpn-connections" {
			testutil.LogUnexpectedRequest(t, w, r)
			return
		}
		page := r.URL.Query().Get("page")
		rows := []map[string]any{{"id": "other", "name": "first"}}
		if page == "2" {
			rows = []map[string]any{{"id": testConnID, "name": "wanted"}}
		}
		testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": rows, "meta": map[string]any{"hasNextPage": page == "1"}})
	})

	found, err := FindVpnConnectionByName(gpcnClient, context.Background(), testVpcID, "wanted")
	if err != nil || found == nil || found.ID != testConnID {
		t.Fatalf("Expected the connection on page 2, got %+v, %v", found, err)
	}
	missing, err := FindVpnConnectionByName(gpcnClient, context.Background(), testVpcID, "absent")
	if err != nil || missing != nil {
		t.Errorf("Expected no connection, got %+v, %v", missing, err)
	}
}

// A canceled apply must not stop the lookups that follow a failed create.
func TestVpcVpnConnectionUnitLookupsAfterFailureSurviveCanceledContext(t *testing.T) {
	t.Parallel()
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/resource/vpcs/" + testVpcID + "/vpn-connections":
			testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": []map[string]any{{"id": testConnID, "name": "wanted"}},
				"meta": map[string]any{"hasNextPage": false}})
		case "/v1/resource/vpcs/" + testVpcID + "/vpn-connections/" + testConnID:
			testutil.WriteJSONResponse(w, map[string]any{"success": true, "data": map[string]any{"id": testConnID, "name": "wanted"}})
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	found, err := FindAfterFailure(gpcnClient, ctx, testVpcID, "wanted")
	if err != nil || found == nil || found.ID != testConnID {
		t.Errorf("Expected the lookup to find the row with a canceled context, got %+v, %v", found, err)
	}
	detail, err := ReadAfterFailure(gpcnClient, ctx, testVpcID, testConnID)
	if err != nil || detail == nil || detail.ID != testConnID {
		t.Errorf("Expected the read to succeed with a canceled context, got %+v, %v", detail, err)
	}
	if _, err := FindVpnConnectionByName(gpcnClient, ctx, testVpcID, "wanted"); err == nil {
		t.Error("Expected a plain lookup on the canceled context to fail")
	}
}

func TestVpcVpnConnectionUnitRetryUnappliedDue(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		applied   bool
		state     string
		jobActive bool
		want      bool
	}{
		"idle and unapplied": {false, StateConnected, false, true},
		"applied":            {true, StateConnected, false, false},
		"creating":           {false, StateCreating, false, false},
		"removing":           {false, StateRemoving, false, false},
		"job active":         {false, StateConnected, true, false},
	} {
		if got := RetryUnappliedDue(test.applied, test.state, test.jobActive); got != test.want {
			t.Errorf("%s: got %v, want %v", name, got, test.want)
		}
	}
}

func removingConflictServer(t *testing.T, details string, rows []string) (*client.GpcnClient, *atomic.Int32) {
	t.Helper()
	var reads atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprintf(w, `{"success":false,"message":"busy","error":{"code":"VPN_STATE_CONFLICT","statusCode":409,"details":%s}}`, details)
			return
		}
		index := int(reads.Add(1)) - 1
		if index >= len(rows) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"success":false,"message":"VPN connection not found","error":{"code":"Resource Not Found","statusCode":404,"details":null}}`)
			return
		}
		fmt.Fprint(w, rows[index])
	})
	return gpcnClient, &reads
}

const removingConnRow = `{"success":true,"data":{"id":"` + testConnID + `","name":"x","state":"removing"}}`

// failedRemovalServer accepts the DELETE, and its job ends failed. The reads
// answer rows in order, and a 404 after them.
func failedRemovalServer(t *testing.T, rows []string) (*client.GpcnClient, *atomic.Int32) {
	t.Helper()
	var reads atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, connAcceptedBody("job-delete"))
		case r.URL.Path == client.JOBS_BASE_URL_V1:
			fmt.Fprint(w, connJobBody("job-delete", "failed"))
		default:
			index := int(reads.Add(1)) - 1
			if index >= len(rows) {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, goneConnBody)
				return
			}
			fmt.Fprint(w, rows[index])
		}
	})
	return gpcnClient, &reads
}

func TestVpcVpnConnectionUnitDeleteFailedJobWaitsForTheRow(t *testing.T) {
	t.Parallel()
	gpcnClient, reads := failedRemovalServer(t, []string{removingConnRow, removingConnRow})

	if err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, time.Minute); err != nil {
		t.Fatalf("Expected the delete to wait for the 404, got %v", err)
	}
	if got := reads.Load(); got != 3 {
		t.Errorf("Expected 3 reads (two removing, one 404), got %d", got)
	}
}

func TestVpcVpnConnectionUnitDeleteFailedJobWaitTimesOut(t *testing.T) {
	t.Parallel()
	gpcnClient, _ := failedRemovalServer(t, slices.Repeat([]string{removingConnRow}, 1000))

	err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, 20*time.Millisecond)
	if !errors.Is(err, ErrRemovalTimeout) {
		t.Errorf("Expected a removal timeout, got %v", err)
	}
}

// A 409 other than RESOURCE_BUSY is a refusal.
func TestVpcVpnConnectionUnitDeleteOtherConflictsAreRefusals(t *testing.T) {
	t.Parallel()
	for name, details := range map[string]string{
		"creating": `{"state":"creating","verb":"delete","failureReason":null}`,
	} {
		gpcnClient, reads := removingConflictServer(t, details, nil)
		err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, time.Minute)
		if code, _ := vpcvpngateways.ParseAPIError(err); code != "VPN_STATE_CONFLICT" {
			t.Errorf("%s: expected the 409 to reach the caller, got %v", name, err)
		}
		if reads.Load() != 0 {
			t.Errorf("%s: expected no wait", name)
		}
	}
}

// A parked removal gets the second DELETE only when the shared deadline leaves
// ResendMinBudget. Below it, the wait reports the failure and sends nothing.
// The test changes the package variable, so it does not run in parallel.
func TestVpcVpnConnectionUnitDeleteParkedWithoutBudgetSendsNoResend(t *testing.T) {
	previous := ResendMinBudget
	ResendMinBudget = time.Minute
	t.Cleanup(func() { ResendMinBudget = previous })

	const reason = "The tunnel is stuck."
	var deletes atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, connAcceptedBody("job-delete"))
			return
		}
		if r.URL.Path == client.JOBS_BASE_URL_V1 {
			fmt.Fprint(w, connJobBody("job-delete", "failed"))
			return
		}
		fmt.Fprintf(w, `{"success":true,"data":{"id":%q,"name":"x","state":"removing","failureReason":%q}}`, testConnID, reason)
	})

	err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, 10*time.Second)
	if want := fmt.Sprintf(ErrFmtRemovalParkedNoTime, reason, ResendMinBudget, testConnID); err == nil || err.Error() != want {
		t.Fatalf("Expected %q, got %v", want, err)
	}
	if got := deletes.Load(); got != 1 {
		t.Errorf("Expected only the first DELETE, got %d", got)
	}
}

// The 202 names the connection in data.resource. A failed create job still
// returns that id, so the caller records the connection.
func TestCreateVpnConnectionReadsAcceptedResource(t *testing.T) {
	t.Parallel()

	accepted := `{"success":true,"data":{` +
		`"job":{"id":"job-1","operation":"create","resourceId":null,"stage":"queued",` +
		`"outcome":null,"progress":0,"message":null,"failureReason":null},` +
		`"resource":{"id":"` + testConnID + `","name":"x","state":"creating"}}}`
	jobs := map[string]string{
		"succeeded": `{"success":true,"data":{"jobs":[{"id":"job-1","operation":"create",` +
			`"resourceId":"` + testConnID + `","stage":"completed","outcome":"succeeded","progress":100,` +
			`"message":null,"failureReason":null}],"notFound":[]}}`,
		"failed": `{"success":true,"data":{"jobs":[{"id":"job-1","operation":"create",` +
			`"resourceId":"` + testConnID + `","stage":"failed","outcome":"failed","progress":30,` +
			`"message":null,"failureReason":"the tunnel did not come up"}],"notFound":[]}}`,
	}
	for name, jobBody := range jobs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/resource/vpcs/"+testVpcID+"/vpn-connections":
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(accepted))
				case r.URL.Path == "/v1/resource/jobs/":
					_, _ = w.Write([]byte(jobBody))
				default:
					testutil.LogUnexpectedRequest(t, w, r)
				}
			})

			id, rowMayExist, err := CreateVpnConnection(gpcnClient, context.Background(), testVpcID, map[string]any{"name": "x"})
			if id != testConnID || !rowMayExist {
				t.Errorf("Expected the connection ID %q and a row, got %q and %v", testConnID, id, rowMayExist)
			}
			if name == "succeeded" && err != nil {
				t.Errorf("Expected no error, got %v", err)
			}
			if name == "failed" && !errors.Is(err, client.ErrJobFailed) {
				t.Errorf("Expected a failed-job error, got %v", err)
			}
		})
	}
}

// busyConnBody is the 409 the API answers while job h1 holds the connection.
// A subnet job holds every connection of its VPC.
const busyConnBody = `{"success":false,"message":"VPN connection is busy: create in progress.",` +
	`"error":{"code":"RESOURCE_BUSY","statusCode":409,"details":{"resourceType":"vpnConnection",` +
	`"resourceId":"` + testConnID + `","heldBy":{"jobId":"h1","operation":"create","verb":"create"}}}}`

const goneConnBody = `{"success":false,"message":"VPN connection not found","error":{"code":"Resource Not Found","statusCode":404,"details":null}}`

// connJobBody is a batch read of one job. An empty outcome is a live job.
func connJobBody(jobID, outcome string) string {
	if outcome == "" {
		return `{"success":true,"data":{"jobs":[{"id":"` + jobID + `","operation":"create","resourceId":null,` +
			`"stage":"running","outcome":null,"progress":10,"message":null,"failureReason":null}],"notFound":[]}}`
	}
	return `{"success":true,"data":{"jobs":[{"id":"` + jobID + `","operation":"delete","resourceId":"` + testConnID + `",` +
		`"stage":"completed","outcome":"` + outcome + `","progress":100,"message":null,"failureReason":null}],"notFound":[]}}`
}

// connAcceptedBody is the 202 of a DELETE or a PUT that started jobID.
func connAcceptedBody(jobID string) string {
	return `{"success":true,"data":{"job":{"id":"` + jobID + `","operation":"delete","resourceId":"` + testConnID + `",` +
		`"stage":"queued","outcome":null,"progress":0,"message":null,"failureReason":null},` +
		`"resource":{"id":"` + testConnID + `","name":"x","state":"removing"}}}`
}

type connAnswer struct {
	status int
	body   string
}

// busyConnServer answers each request of a method with the next scripted
// answer, and the last answer repeats. A job poll answers from jobs by job id.
// The counts are per method, and per job id for the polls.
type busyConnServer struct {
	mu      sync.Mutex
	answers map[string][]connAnswer
	jobs    map[string]string
	counts  map[string]int
	bodies  [][]byte
	// holdRepeatPollUntil delays every poll of a job after its first one.
	holdRepeatPollUntil time.Time
}

func (s *busyConnServer) count(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[key]
}

func (s *busyConnServer) client(t *testing.T) *client.GpcnClient {
	t.Helper()
	s.counts = map[string]int{}
	return apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read the request body: %v", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path == client.JOBS_BASE_URL_V1 {
			var request struct {
				JobIDs []string `json:"jobIds"`
			}
			if err := json.Unmarshal(body, &request); err != nil || len(request.JobIDs) != 1 {
				t.Errorf("unexpected job poll %s", body)
				return
			}
			s.counts["poll "+request.JobIDs[0]]++
			if s.counts["poll "+request.JobIDs[0]] > 1 {
				time.Sleep(time.Until(s.holdRepeatPollUntil))
			}
			_, _ = w.Write([]byte(s.jobs[request.JobIDs[0]]))
			return
		}
		if r.Method == http.MethodPut {
			s.bodies = append(s.bodies, body)
		}
		answers := s.answers[r.Method]
		if len(answers) == 0 {
			testutil.LogUnexpectedRequest(t, w, r)
			return
		}
		index := min(s.counts[r.Method], len(answers)-1)
		s.counts[r.Method]++
		w.WriteHeader(answers[index].status)
		_, _ = w.Write([]byte(answers[index].body))
	})
}

// shortenRemovalPollInterval changes a package variable, so a test that calls
// it does not run in parallel.
func shortenRemovalPollInterval(t *testing.T) {
	t.Helper()
	previous := RemovalPollInterval
	RemovalPollInterval = time.Millisecond
	t.Cleanup(func() { RemovalPollInterval = previous })
}

func TestDeleteVpnConnectionWaitsOutBusyHolder(t *testing.T) {
	shortenRemovalPollInterval(t)
	server := &busyConnServer{
		answers: map[string][]connAnswer{http.MethodDelete: {
			{http.StatusConflict, busyConnBody},
			{http.StatusAccepted, connAcceptedBody("job-delete")},
		}},
		jobs: map[string]string{"h1": connJobBody("h1", "succeeded"), "job-delete": connJobBody("job-delete", "succeeded")},
	}
	gpcnClient := server.client(t)

	if err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, time.Minute); err != nil {
		t.Fatalf("Expected the DELETE after the holder to succeed, got %v", err)
	}
	if got := server.count(http.MethodDelete); got != 2 {
		t.Errorf("Expected 2 DELETEs, got %d", got)
	}
	if got := server.count("poll h1"); got != 1 {
		t.Errorf("Expected one poll of the holder, got %d", got)
	}
}

func TestDeleteVpnConnectionReturnsHolderDeadline(t *testing.T) {
	shortenRemovalPollInterval(t)
	server := &busyConnServer{
		answers: map[string][]connAnswer{http.MethodDelete: {{http.StatusConflict, busyConnBody}}},
		jobs:    map[string]string{"h1": connJobBody("h1", "")},
	}
	gpcnClient := server.client(t)

	err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, 300*time.Millisecond)
	if !errors.Is(err, client.ErrHolderStillRunning) {
		t.Fatalf("Expected the holder deadline error, got %v", err)
	}
	if got := server.count(http.MethodDelete); got != 1 {
		t.Errorf("Expected one DELETE, got %d", got)
	}
}

// The busy answer to the resend waits out the holder. The DELETE after it is
// still the one resend, so a row that then goes reads as removed.
func TestResendDeleteWaitsOutBusyHolder(t *testing.T) {
	shortenRemovalPollInterval(t)
	const reason = "The tunnel is stuck."
	parked := fmt.Sprintf(`{"success":true,"data":{"id":%q,"name":"x","state":"removing","failureReason":%q}}`, testConnID, reason)
	failed := `{"success":true,"data":{"jobs":[{"id":"job-delete","operation":"delete","resourceId":"` + testConnID + `",` +
		`"stage":"failed","outcome":"failed","progress":40,"message":null,"failureReason":"` + reason + `"}],"notFound":[]}}`
	server := &busyConnServer{
		answers: map[string][]connAnswer{
			http.MethodDelete: {
				{http.StatusAccepted, connAcceptedBody("job-delete")},
				{http.StatusConflict, busyConnBody},
				{http.StatusAccepted, connAcceptedBody("job-resend")},
			},
			http.MethodGet: {{http.StatusOK, parked}, {http.StatusNotFound, goneConnBody}},
		},
		jobs: map[string]string{
			"job-delete": failed,
			"h1":         connJobBody("h1", "succeeded"),
			"job-resend": connJobBody("job-resend", "succeeded"),
		},
	}
	gpcnClient := server.client(t)

	if err := deleteVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID, time.Millisecond, time.Minute); err != nil {
		t.Fatalf("Expected the resend after the holder to remove the connection, got %v", err)
	}
	if got := server.count(http.MethodDelete); got != 3 {
		t.Errorf("Expected 3 DELETEs (the removal, the busy resend, the resend), got %d", got)
	}
	if got := server.count("poll job-resend"); got != 1 {
		t.Errorf("Expected one poll of the resend job, got %d", got)
	}
}

func TestUpdateVpnConnectionWaitsOutBusyHolder(t *testing.T) {
	shortenRemovalPollInterval(t)
	server := &busyConnServer{
		answers: map[string][]connAnswer{http.MethodPut: {
			{http.StatusConflict, busyConnBody},
			{http.StatusAccepted, connAcceptedBody("job-update")},
		}},
		jobs: map[string]string{"h1": connJobBody("h1", "succeeded"), "job-update": connJobBody("job-update", "succeeded")},
	}
	gpcnClient := server.client(t)

	accepted, err := UpdateVpnConnection(gpcnClient, context.Background(), testVpcID, testConnID,
		map[string]any{"description": "edge", "dpd": false})
	if err != nil || !accepted {
		t.Fatalf("accepted = %v, err = %v; want true, nil", accepted, err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.bodies) != 2 {
		t.Fatalf("Expected 2 PUTs, got %d", len(server.bodies))
	}
	if len(server.bodies[0]) == 0 || !bytes.Equal(server.bodies[0], server.bodies[1]) {
		t.Errorf("Expected the same body twice, got %s and %s", server.bodies[0], server.bodies[1])
	}
	if got := server.counts["poll job-update"]; got != 1 {
		t.Errorf("Expected one poll of the update job, got %d", got)
	}
}

// busyChainConnServer answers every request of the method with a 409
// RESOURCE_BUSY that names a new holder, h1, h2 and so on. Every holder ends
// on its first poll. The counter holds the busy answers.
func busyChainConnServer(t *testing.T, method string) (*client.GpcnClient, *atomic.Int32) {
	t.Helper()
	var busy atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == client.JOBS_BASE_URL_V1:
			ids, _ := testutil.ReadRequestBody(r)["jobIds"].([]any)
			jobID, _ := ids[0].(string)
			_, _ = w.Write([]byte(connJobBody(jobID, "succeeded")))
		case r.Method == method:
			holder := fmt.Sprintf("h%d", busy.Add(1))
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(strings.Replace(busyConnBody, `"jobId":"h1"`, `"jobId":"`+holder+`"`, 1)))
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	})
	return gpcnClient, &busy
}

// setBusyChainInterval changes a package variable, so a test that calls it
// does not run in parallel.
func setBusyChainInterval(t *testing.T) {
	t.Helper()
	previous := RemovalPollInterval
	RemovalPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { RemovalPollInterval = previous })
}

const busyChainTimeout = 300 * time.Millisecond

func assertBusyChainStopped(t *testing.T, err error, elapsed time.Duration, busy *atomic.Int32) {
	t.Helper()
	if !errors.Is(err, client.ErrBusyWaitExhausted) {
		t.Fatalf("Expected the busy wait error, got %v", err)
	}
	if elapsed >= 3*busyChainTimeout {
		t.Errorf("Expected the chain to stop near the %s deadline, took %s", busyChainTimeout, elapsed)
	}
	if got := busy.Load(); got < 2 {
		t.Errorf("Expected a chain of holders, got %d busy answers", got)
	}
}

// Each busy answer names a new holder that ends at once. The deadline is
// shared, so the chain still stops at it.
func TestDeleteVpnConnectionBusyChainStopsAtDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, busy := busyChainConnServer(t, http.MethodDelete)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := deleteVpnConnection(gpcnClient, ctx, testVpcID, testConnID, 10*time.Millisecond, busyChainTimeout)
	assertBusyChainStopped(t, err, time.Since(start), busy)
}

func TestUpdateVpnConnectionBusyChainStopsAtDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, busy := busyChainConnServer(t, http.MethodPut)
	gpcnClient.Config().PollingTimeout = busyChainTimeout

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	accepted, err := UpdateVpnConnection(gpcnClient, ctx, testVpcID, testConnID, map[string]any{"dpd": false})
	assertBusyChainStopped(t, err, time.Since(start), busy)
	if accepted {
		t.Error("Expected a PUT that the API never took to read as not accepted")
	}
}

func TestResendDeleteBusyChainStopsAtDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, busy := busyChainConnServer(t, http.MethodDelete)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, _, err := resendDelete(gpcnClient, ctx, testVpcID, testConnID, start, busyChainTimeout)
	assertBusyChainStopped(t, err, time.Since(start), busy)
}

const notVisibleHolderTimeout = time.Second

// notVisibleHolderServer makes the deadline pass inside the second holder read.
func notVisibleHolderServer(method string) *busyConnServer {
	return &busyConnServer{
		answers:             map[string][]connAnswer{method: {{http.StatusConflict, busyConnBody}}},
		jobs:                map[string]string{"h1": `{"success":true,"data":{"jobs":[],"notFound":["h1"]}}`},
		holdRepeatPollUntil: time.Now().Add(notVisibleHolderTimeout + 200*time.Millisecond),
	}
}

func assertNamesNotVisibleHolder(t *testing.T, err error, sent int) {
	t.Helper()
	if !errors.Is(err, client.ErrHolderNotVisible) {
		t.Fatalf("Expected the not-visible holder error, got %v", err)
	}
	if !errors.Is(err, client.ErrBusyWaitExhausted) {
		t.Errorf("Expected the busy wait error, got %v", err)
	}
	if want := "the wait for job h1 ran out after "; !strings.HasPrefix(err.Error(), want) {
		t.Errorf("Expected the error to start with %q, got %q", want, err.Error())
	}
	if sent < 2 {
		t.Errorf("Expected more than one request before the deadline, got %d", sent)
	}
}

func TestUpdateVpnConnectionNamesAHolderTheKeyCannotReadAtTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	server := notVisibleHolderServer(http.MethodPut)
	gpcnClient := server.client(t)
	gpcnClient.Config().PollingTimeout = notVisibleHolderTimeout

	accepted, err := UpdateVpnConnection(gpcnClient, t.Context(), testVpcID, testConnID, map[string]any{"dpd": false})
	assertNamesNotVisibleHolder(t, err, server.count(http.MethodPut))
	if accepted {
		t.Error("Expected a PUT that the API never took to read as not accepted")
	}
}

func TestDeleteVpnConnectionNamesAHolderTheKeyCannotReadAtTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	server := notVisibleHolderServer(http.MethodDelete)
	gpcnClient := server.client(t)

	err := deleteVpnConnection(gpcnClient, t.Context(), testVpcID, testConnID, 10*time.Millisecond, notVisibleHolderTimeout)
	assertNamesNotVisibleHolder(t, err, server.count(http.MethodDelete))
}

func TestResendDeleteNamesAHolderTheKeyCannotReadAtTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	server := notVisibleHolderServer(http.MethodDelete)
	gpcnClient := server.client(t)

	_, _, err := resendDelete(gpcnClient, t.Context(), testVpcID, testConnID, time.Now(), notVisibleHolderTimeout)
	assertNamesNotVisibleHolder(t, err, server.count(http.MethodDelete))
}

// The cancel comes after the holder read, while the loop sleeps.
func TestUpdateVpnConnectionCancelledWaitIsNotSent(t *testing.T) {
	setBusyChainInterval(t)
	RemovalPollInterval = time.Minute
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var puts atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == client.JOBS_BASE_URL_V1:
			_, _ = w.Write([]byte(connJobBody("h1", "succeeded")))
			time.AfterFunc(200*time.Millisecond, cancel)
		case r.Method == http.MethodPut:
			puts.Add(1)
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(busyConnBody))
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	})

	accepted, err := UpdateVpnConnection(gpcnClient, ctx, testVpcID, testConnID, map[string]any{"dpd": false})
	if !errors.Is(err, client.ErrBusyWaitExhausted) {
		t.Errorf("Expected the busy wait error, got %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Expected the cancel in the error, got %v", err)
	}
	if accepted {
		t.Error("Expected a PUT that the API never took to read as not accepted")
	}
	if got := puts.Load(); got != 1 {
		t.Errorf("Expected one PUT, got %d", got)
	}
}

// sharedDeadlineServer answers the first request of the method with a 409
// RESOURCE_BUSY whose holder ends after holderDelay. The next request gets a
// 202 after acceptDelay, and its job never ends. The counter holds the
// requests of the method.
func sharedDeadlineServer(t *testing.T, method string, holderDelay, acceptDelay time.Duration) (*client.GpcnClient, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == client.JOBS_BASE_URL_V1:
			ids, _ := testutil.ReadRequestBody(r)["jobIds"].([]any)
			jobID, _ := ids[0].(string)
			if jobID == "h1" {
				time.Sleep(holderDelay)
				_, _ = w.Write([]byte(connJobBody(jobID, "succeeded")))
				return
			}
			_, _ = w.Write([]byte(connJobBody(jobID, "")))
		case r.Method == method && sent.Add(1) == 1:
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(busyConnBody))
		case r.Method == method:
			time.Sleep(acceptDelay)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(connAcceptedBody("job-live")))
		default:
			testutil.LogUnexpectedRequest(t, w, r)
		}
	})
	return gpcnClient, &sent
}

// The holder ends before the deadline, so the second request goes out. The
// deadline passes while that request waits for its 202.
const (
	sharedDeadlineTimeout     = 400 * time.Millisecond
	sharedDeadlineHolderDelay = 250 * time.Millisecond
	sharedDeadlineAcceptDelay = 200 * time.Millisecond
)

func assertPollSharedTheDeadline(t *testing.T, err error, elapsed time.Duration) {
	t.Helper()
	if !errors.Is(err, client.ErrLongPollingTimeout) {
		t.Fatalf("Expected the polling timeout, got %v", err)
	}
	if elapsed >= 3*sharedDeadlineTimeout {
		t.Errorf("Expected the job poll to stop near the %s deadline, took %s", sharedDeadlineTimeout, elapsed)
	}
}

// The job poll after a busy wait gets what is left of the polling timeout.
func TestUpdateVpnConnectionPollSharesTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, _ := sharedDeadlineServer(t, http.MethodPut, sharedDeadlineHolderDelay, sharedDeadlineAcceptDelay)
	gpcnClient.Config().PollingTimeout = sharedDeadlineTimeout

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	accepted, err := UpdateVpnConnection(gpcnClient, ctx, testVpcID, testConnID, map[string]any{"dpd": false})
	assertPollSharedTheDeadline(t, err, time.Since(start))
	if !accepted {
		t.Error("Expected the PUT that answered 202 to read as accepted")
	}
}

func TestDeleteVpnConnectionPollSharesTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, _ := sharedDeadlineServer(t, http.MethodDelete, sharedDeadlineHolderDelay, sharedDeadlineAcceptDelay)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := deleteVpnConnection(gpcnClient, ctx, testVpcID, testConnID, 10*time.Millisecond, sharedDeadlineTimeout)
	assertPollSharedTheDeadline(t, err, time.Since(start))
}

// The holder ends after the deadline, so the request does not go out again.
const (
	passedDeadlineTimeout     = 400 * time.Millisecond
	passedDeadlineHolderDelay = 450 * time.Millisecond
)

func assertSentNothingAfterTheDeadline(t *testing.T, ctx context.Context, err error, sent *atomic.Int32) {
	t.Helper()
	if !errors.Is(err, client.ErrBusyWaitExhausted) {
		t.Fatalf("Expected the busy wait error, got %v", err)
	}
	if errors.Is(err, client.ErrHolderStillRunning) {
		t.Errorf("Expected an error that does not say the holder still runs, got %v", err)
	}
	if want := "job h1 ended as the wait for it ran out after "; !strings.HasPrefix(err.Error(), want) {
		t.Errorf("Expected the error to start with %q, got %q", want, err.Error())
	}
	if got := sent.Load(); got != 1 {
		t.Errorf("Expected one request, got %d", got)
	}
	if ctx.Err() != nil {
		t.Errorf("Expected the call to end before the context deadline, got %v", ctx.Err())
	}
}

func TestUpdateVpnConnectionSendsNothingAfterTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, sent := sharedDeadlineServer(t, http.MethodPut, passedDeadlineHolderDelay, 0)
	gpcnClient.Config().PollingTimeout = passedDeadlineTimeout

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	accepted, err := UpdateVpnConnection(gpcnClient, ctx, testVpcID, testConnID, map[string]any{"dpd": false})
	assertSentNothingAfterTheDeadline(t, ctx, err, sent)
	if accepted {
		t.Error("Expected a PUT that the API never took to read as not accepted")
	}
}

func TestDeleteVpnConnectionSendsNothingAfterTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, sent := sharedDeadlineServer(t, http.MethodDelete, passedDeadlineHolderDelay, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := deleteVpnConnection(gpcnClient, ctx, testVpcID, testConnID, 10*time.Millisecond, passedDeadlineTimeout)
	assertSentNothingAfterTheDeadline(t, ctx, err, sent)
}

func TestResendDeleteSendsNothingAfterTheDeadline(t *testing.T) {
	setBusyChainInterval(t)
	gpcnClient, sent := sharedDeadlineServer(t, http.MethodDelete, passedDeadlineHolderDelay, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := resendDelete(gpcnClient, ctx, testVpcID, testConnID, time.Now(), passedDeadlineTimeout)
	assertSentNothingAfterTheDeadline(t, ctx, err, sent)
}

// The API refuses the only POST with a 429, and the cancel comes during the
// backoff. No connection can exist, so Create looks for none.
func TestCreateVpnConnectionCancelledInA429BackoffHasNoRow(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	answered := make(chan struct{}, 1)
	gpcnClient := apiServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			testutil.LogUnexpectedRequest(t, w, r)
			return
		}
		posts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"message":"slow down"}`)
		select {
		case answered <- struct{}{}:
		default:
		}
	})
	gpcnClient.Config().MaxRetries = 1
	gpcnClient.Config().InitialRetryDelay = 5 * time.Second
	gpcnClient.Config().MaxRetryDelay = 10 * time.Second

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-answered
		time.AfterFunc(100*time.Millisecond, cancel)
	}()

	id, rowMayExist, err := CreateVpnConnection(gpcnClient, ctx, testVpcID, map[string]any{"name": "x"})
	if id != "" || rowMayExist {
		t.Errorf("id = %q, rowMayExist = %v, want no ID and no row; error: %v", id, rowMayExist, err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want it to match context.Canceled", err)
	}
	if got := posts.Load(); got != 1 {
		t.Errorf("POSTs = %d, want 1", got)
	}
}
