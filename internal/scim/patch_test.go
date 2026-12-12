package scim

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func ops(t *testing.T, s string) []PatchOp {
	t.Helper()
	var p struct {
		Operations []PatchOp `json:"Operations"`
	}
	require.NoError(t, json.Unmarshal([]byte(s), &p))
	return p.Operations
}

// The requests below are the shapes Entra ID and Okta send (ADR 0048).
func TestPatchUser(t *testing.T) {
	cur := UserInput{UserName: "ana", ExternalID: "e1", DisplayName: "Ana", Active: true}
	cases := []struct {
		name string
		ops  string
		want UserInput
		err  string
	}{
		{"entra deactivates with a string", `{"Operations":[{"op":"Replace","path":"active","value":"False"}]}`,
			UserInput{UserName: "ana", ExternalID: "e1", DisplayName: "Ana"}, ""},
		{"okta deactivates with no path", `{"Operations":[{"op":"replace","value":{"active":false}}]}`,
			UserInput{UserName: "ana", ExternalID: "e1", DisplayName: "Ana"}, ""},
		{"schema-qualified path", `{"Operations":[{"op":"replace","path":"urn:ietf:params:scim:schemas:core:2.0:User:active","value":false}]}`,
			UserInput{UserName: "ana", ExternalID: "e1", DisplayName: "Ana"}, ""},
		{"rename and drop externalId", `{"Operations":[{"op":"Replace","path":"userName","value":"Ana.B"},{"op":"remove","path":"externalId"}]}`,
			UserInput{UserName: "Ana.B", DisplayName: "Ana", Active: true}, ""},
		{"attributes not kept are ignored", `{"Operations":[{"op":"add","path":"name.givenName","value":"A"},{"op":"replace","path":"emails[type eq \"work\"].value","value":"a@x"}]}`,
			cur, ""},
		{"a null active is no change", `{"Operations":[{"op":"replace","value":{"displayName":"A","active":null}}]}`,
			UserInput{UserName: "ana", ExternalID: "e1", DisplayName: "A", Active: true}, ""},
		{"active must be a boolean", `{"Operations":[{"op":"replace","path":"active","value":"no"}]}`, cur, "must be a boolean"},
		{"userName cannot be removed", `{"Operations":[{"op":"remove","path":"userName"}]}`, cur, "cannot be removed"},
		{"unknown op", `{"Operations":[{"op":"move","path":"active","value":true}]}`, cur, "unknown PATCH op"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := patchUser(cur, ops(t, c.ops))
			if c.err != "" {
				require.ErrorContains(t, err, c.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

func TestPatchGroup(t *testing.T) {
	base := groupState{GroupInput: GroupInput{DisplayName: "devs", ExternalID: "x"}}
	cases := []struct {
		name string
		ops  string
		want groupState
		err  string
	}{
		{"entra adds members", `{"Operations":[{"op":"Add","path":"members","value":[{"value":"u1"},{"value":"u2"}]}]}`,
			groupState{GroupInput: base.GroupInput, add: []string{"u1", "u2"}}, ""},
		{"entra removes one member", `{"Operations":[{"op":"Remove","path":"members[value eq \"u1\"]"}]}`,
			groupState{GroupInput: base.GroupInput, remove: []string{"u1"}}, ""},
		{"okta removes with a value list", `{"Operations":[{"op":"remove","path":"members","value":[{"value":"u2"}]}]}`,
			groupState{GroupInput: base.GroupInput, remove: []string{"u2"}}, ""},
		{"add then remove the same member", `{"Operations":[{"op":"add","path":"members","value":[{"value":"u1"}]},{"op":"remove","path":"members[value eq \"u1\"]"}]}`,
			groupState{GroupInput: base.GroupInput, add: []string{}, remove: []string{"u1"}}, ""},
		{"remove then add the same member", `{"Operations":[{"op":"remove","path":"members[value eq \"u1\"]"},{"op":"add","path":"members","value":[{"value":"u1"}]}]}`,
			groupState{GroupInput: base.GroupInput, add: []string{"u1"}, remove: []string{}}, ""},
		{"replace members, then add", `{"Operations":[{"op":"replace","path":"members","value":[{"value":"u1"}]},{"op":"add","path":"members","value":[{"value":"u2"},{"value":"u1"}]}]}`,
			groupState{GroupInput: GroupInput{DisplayName: "devs", ExternalID: "x", Members: []string{"u1", "u2"}}, set: true}, ""},
		{"remove all members", `{"Operations":[{"op":"remove","path":"members"}]}`,
			groupState{GroupInput: base.GroupInput, set: true}, ""},
		{"rename with no path", `{"Operations":[{"op":"replace","value":{"id":"g","displayName":"core"}}]}`,
			groupState{GroupInput: GroupInput{DisplayName: "core", ExternalID: "x"}}, ""},
		{"drop externalId", `{"Operations":[{"op":"remove","path":"externalId"}]}`,
			groupState{GroupInput: GroupInput{DisplayName: "devs"}}, ""},
		{"displayName cannot be removed", `{"Operations":[{"op":"remove","path":"displayName"}]}`, base, "cannot be removed"},
		{"a member filter only removes", `{"Operations":[{"op":"add","path":"members[value eq \"u1\"]","value":"x"}]}`, base, "only remove"},
		{"members need values", `{"Operations":[{"op":"add","path":"members","value":[{"display":"a"}]}]}`, base, "no value"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := patchGroup(base, ops(t, c.ops))
			if c.err != "" {
				require.ErrorContains(t, err, c.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

func TestParseUser(t *testing.T) {
	in, err := ParseUser(json.RawMessage(`{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"UserName":"Ana@X.io",
		"externalId":"e1","name":{"givenName":"Ana"},"emails":[{"value":"ana@x.io"}]}`))
	require.NoError(t, err)
	require.Equal(t, UserInput{UserName: "Ana@X.io", ExternalID: "e1", Active: true}, in, "active by default; names are case-insensitive")
	in, err = ParseUser(json.RawMessage(`{"userName":"bo","active":"False"}`))
	require.NoError(t, err)
	require.False(t, in.Active)
	_, err = ParseUser(json.RawMessage(`["x"]`))
	require.ErrorContains(t, err, "JSON object")
	bad := UserInput{UserName: "bad name!"}
	require.ErrorContains(t, bad.normalize(), "not a valid Bloomery user id")
}

func TestParseFilter(t *testing.T) {
	cases := []struct {
		filter string
		want   Filter
		err    string
	}{
		{``, Filter{}, ""},
		{`userName eq "ana@x.io"`, Filter{"username": "ana@x.io"}, ""},
		{`UserName EQ "a \"q\" b"`, Filter{"username": `a "q" b`}, ""},
		{`externalId eq "e1" and userName eq "ana"`, Filter{"externalid": "e1", "username": "ana"}, ""},
		{`urn:ietf:params:scim:schemas:core:2.0:User:userName eq "ana"`, Filter{"username": "ana"}, ""},
		{`userName sw "a"`, nil, "only eq"},
		{`userName eq "a" or userName eq "b"`, nil, "only and"},
		{`displayName eq "a"`, nil, "not supported"},
		{`userName eq "a" and userName eq "b"`, nil, "compared twice"},
		{`userName eq "a`, nil, "cannot parse"},
		{`userName eq "a" and`, nil, "cannot parse"},
		{`userName eq a`, nil, "cannot parse"},
	}
	for _, c := range cases {
		got, err := ParseFilter(c.filter, userSchema, "username", "externalid")
		if c.err != "" {
			require.ErrorContains(t, err, c.err, c.filter)
			continue
		}
		require.NoError(t, err, c.filter)
		require.Equal(t, c.want, got, c.filter)
	}
}
