package client

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zilliztech/terraform-provider-zillizcloud/internal/util/conv"
)

func checkClusterKeyIdentifierWire(t *testing.T, payload []byte, want *string) {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(payload, &fields))
	require.NotContains(t, fields, "awsCseKeyArn")
	if want == nil {
		require.NotContains(t, fields, "keyIdentifier")
		return
	}
	// A map alone would hide duplicate JSON keys produced by embedded aliases.
	require.Equal(t, 1, bytes.Count(payload, []byte(`"keyIdentifier"`)))
	require.NotEqual(t, "null", string(fields["keyIdentifier"]))
	var key string
	require.NoError(t, json.Unmarshal(fields["keyIdentifier"], &key))
	require.Equal(t, *want, key)
}

func TestClusterKeyIdentifierJSONCompatibility(t *testing.T) {
	key := "arn:aws:kms:us-west-2:123456789012:key/example"
	for _, tc := range []struct {
		name      string
		canonical *string
		legacy    *string
		want      *string
	}{
		{name: "old only", legacy: &key, want: &key},
		{name: "new only", canonical: &key, want: &key},
		{name: "both same", canonical: &key, legacy: &key, want: &key},
		{name: "none"},
		{name: "explicit canonical empty", canonical: conv.StringPtr(""), want: conv.StringPtr("")},
		{name: "explicit legacy empty", legacy: conv.StringPtr(""), want: conv.StringPtr("")},
		{name: "both empty", canonical: conv.StringPtr(""), legacy: conv.StringPtr(""), want: conv.StringPtr("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// These literals also enforce the public source-compatible field types:
			// the response alias is string, while the create alias is *string.
			params := CreateClusterParams{KeyIdentifier: tc.canonical, AwsCseKeyArn: tc.legacy}
			payload, err := json.Marshal(params)
			require.NoError(t, err)
			checkClusterKeyIdentifierWire(t, payload, tc.want)

			var oldKey string
			if tc.legacy != nil {
				oldKey = *tc.legacy
			}
			cluster := Cluster{KeyIdentifier: tc.canonical, AwsCseKeyArn: oldKey}
			payload, err = json.Marshal(cluster)
			require.NoError(t, err)
			want := tc.want
			if tc.canonical == nil && oldKey == "" {
				// The historical response string cannot represent explicit presence.
				want = nil
			}
			checkClusterKeyIdentifierWire(t, payload, want)
		})
	}
}

func TestClusterKeyIdentifierJSONConflicts(t *testing.T) {
	canonical, legacy := "canonical-key-do-not-echo", "legacy-key-do-not-echo"
	for name, value := range map[string]any{
		"response": Cluster{KeyIdentifier: &canonical, AwsCseKeyArn: legacy},
		"create":   CreateClusterParams{KeyIdentifier: &canonical, AwsCseKeyArn: &legacy},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := json.Marshal(value)
			require.Error(t, err)
			require.NotContains(t, err.Error(), canonical)
			require.NotContains(t, err.Error(), legacy)
		})
	}
	for _, value := range []any{
		Cluster{KeyIdentifier: conv.StringPtr(""), AwsCseKeyArn: legacy},
		CreateClusterParams{KeyIdentifier: conv.StringPtr(""), AwsCseKeyArn: &legacy},
		CreateClusterParams{KeyIdentifier: &canonical, AwsCseKeyArn: conv.StringPtr("")},
	} {
		_, err := json.Marshal(value)
		require.Error(t, err, "an explicitly empty pointer must not silently override a different supplied alias")
	}
}

func TestClusterKeyIdentifierJSONDecode(t *testing.T) {
	key := "projects/key-project/locations/us-west1/keyRings/example/cryptoKeys/example"
	for _, tc := range []struct {
		name string
		json string
		want *string
	}{
		{name: "present", json: `{"projectId":"proj","keyIdentifier":"` + key + `"}`, want: &key},
		{name: "omitted", json: `{"projectId":"proj"}`},
		{name: "null", json: `{"projectId":"proj","keyIdentifier":null}`},
		{name: "empty", json: `{"projectId":"proj","keyIdentifier":""}`, want: conv.StringPtr("")},
		{name: "legacy wire is not inferred", json: `{"projectId":"proj","awsCseKeyArn":"old-wire-value"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cluster Cluster
			require.NoError(t, json.Unmarshal([]byte(tc.json), &cluster))
			require.Equal(t, "proj", cluster.ProjectId)
			require.Equal(t, tc.want, cluster.KeyIdentifier)
			var oldKey string
			if tc.want != nil {
				oldKey = *tc.want
			}
			require.Equal(t, oldKey, cluster.AwsCseKeyArn)

			var params CreateClusterParams
			require.NoError(t, json.Unmarshal([]byte(tc.json), &params))
			require.Equal(t, "proj", params.ProjectId)
			require.Equal(t, tc.want, params.KeyIdentifier)
			require.Equal(t, tc.want, params.AwsCseKeyArn)
		})
	}

	for _, raw := range []string{`{"keyIdentifier":123}`, `{"keyIdentifier":`, `[]`} {
		require.Error(t, json.Unmarshal([]byte(raw), &Cluster{}))
		require.Error(t, json.Unmarshal([]byte(raw), &CreateClusterParams{}))
	}
}

func TestClusterKeyIdentifierJSONDecodeReusedDestination(t *testing.T) {
	key := "legacy-key"
	cluster := Cluster{ProjectId: "proj", ClusterName: "before", AwsCseKeyArn: key}
	params := CreateClusterParams{ProjectId: "proj", ClusterName: "before", AwsCseKeyArn: &key}

	// Match encoding/json's partial-update behavior while normalizing an old
	// source-compatible destination whose canonical field was never initialized.
	require.NoError(t, json.Unmarshal([]byte(`{"clusterName":"after"}`), &cluster))
	require.Equal(t, "proj", cluster.ProjectId)
	require.Equal(t, "after", cluster.ClusterName)
	require.Equal(t, &key, cluster.KeyIdentifier)
	require.Equal(t, key, cluster.AwsCseKeyArn)
	require.NoError(t, json.Unmarshal([]byte(`{"clusterName":"after"}`), &params))
	require.Equal(t, "proj", params.ProjectId)
	require.Equal(t, "after", params.ClusterName)
	require.Equal(t, &key, params.KeyIdentifier)
	require.Equal(t, &key, params.AwsCseKeyArn)

	require.NoError(t, json.Unmarshal([]byte(`{"keyIdentifier":null}`), &cluster))
	require.Nil(t, cluster.KeyIdentifier)
	require.Empty(t, cluster.AwsCseKeyArn)
	require.Equal(t, "proj", cluster.ProjectId)
	require.Equal(t, "after", cluster.ClusterName)
	require.NoError(t, json.Unmarshal([]byte(`{"keyIdentifier":null}`), &params))
	require.Nil(t, params.KeyIdentifier)
	require.Nil(t, params.AwsCseKeyArn)
	require.Equal(t, "proj", params.ProjectId)
	require.Equal(t, "after", params.ClusterName)
}

func TestCreateClusterKeyIdentifierJSONPreservesFields(t *testing.T) {
	replica, minCU, maxCU := 2, 4, 8
	params := CreateClusterParams{
		Plan:         conv.StringPtr("Enterprise"),
		ClusterName:  "encrypted",
		CUType:       "Performance-optimized",
		ProjectId:    "proj-test",
		RegionId:     "aws-us-west-2",
		Replica:      &replica,
		Autoscaling:  &AutoscalingConfig{CU: &AutoscalingPolicy{Min: &minCU, Max: &maxCU}},
		Labels:       map[string]string{"env": "test"},
		BucketInfo:   &BucketInfo{BucketName: "bucket", Prefix: conv.StringPtr("data/")},
		AwsCseKeyArn: conv.StringPtr("key"),
		Version:      &ClusterVersionSelection{MilvusVersion: "2.6.0", Channel: "stable"},
	}
	payload, err := json.Marshal(params)
	require.NoError(t, err)
	require.JSONEq(t, `{
  "plan":"Enterprise", "clusterName":"encrypted", "cuType":"Performance-optimized",
  "projectId":"proj-test", "regionId":"aws-us-west-2", "replica":2,
  "autoscaling":{"cu":{"min":4,"max":8}}, "labels":{"env":"test"},
  "bucketInfo":{"bucketName":"bucket","prefix":"data/"}, "keyIdentifier":"key",
  "version":{"milvusVersion":"2.6.0","channel":"stable"}
}`, string(payload))
	var decoded CreateClusterParams
	require.NoError(t, json.Unmarshal(payload, &decoded))
	params.KeyIdentifier = params.AwsCseKeyArn
	params.decodedKey = params.AwsCseKeyArn
	require.Equal(t, params, decoded)
}

func TestClusterKeyIdentifierJSONRoundTripSingleAliasMutation(t *testing.T) {
	const initialKey = "arn:aws:kms:us-west-2:123456789012:key/initial"
	const updatedKey = "arn:aws:kms:us-west-2:123456789012:key/updated"
	const conflictKey = "arn:aws:kms:us-west-2:123456789012:key/conflict"
	raw := []byte(`{"projectId":"proj","regionId":"aws-us-west-2","keyIdentifier":"` + initialKey + `"}`)

	t.Run("CreateClusterParams legacy update", func(t *testing.T) {
		var params CreateClusterParams
		require.NoError(t, json.Unmarshal(raw, &params))
		params.AwsCseKeyArn = conv.StringPtr(updatedKey)
		payload, err := json.Marshal(params)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, conv.StringPtr(updatedKey))
	})

	t.Run("CreateClusterParams legacy clear", func(t *testing.T) {
		var params CreateClusterParams
		require.NoError(t, json.Unmarshal(raw, &params))
		params.AwsCseKeyArn = nil
		payload, err := json.Marshal(params)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, nil)
	})

	t.Run("CreateClusterParams canonical update", func(t *testing.T) {
		var params CreateClusterParams
		require.NoError(t, json.Unmarshal(raw, &params))
		params.KeyIdentifier = conv.StringPtr(updatedKey)
		payload, err := json.Marshal(params)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, conv.StringPtr(updatedKey))
	})

	t.Run("CreateClusterParams canonical clear", func(t *testing.T) {
		var params CreateClusterParams
		require.NoError(t, json.Unmarshal(raw, &params))
		params.KeyIdentifier = nil
		payload, err := json.Marshal(params)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, nil)
	})

	t.Run("CreateClusterParams both mutated to conflicting values still errors", func(t *testing.T) {
		var params CreateClusterParams
		require.NoError(t, json.Unmarshal(raw, &params))
		params.KeyIdentifier = conv.StringPtr(updatedKey)
		params.AwsCseKeyArn = conv.StringPtr(conflictKey)
		_, err := json.Marshal(params)
		require.Error(t, err)
	})

	t.Run("Cluster legacy update and clear", func(t *testing.T) {
		var cluster Cluster
		require.NoError(t, json.Unmarshal(raw, &cluster))
		cluster.AwsCseKeyArn = updatedKey
		payload, err := json.Marshal(cluster)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, conv.StringPtr(updatedKey))

		cluster.AwsCseKeyArn = ""
		payload, err = json.Marshal(cluster)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, nil)
	})

	t.Run("Cluster empty key round-trip", func(t *testing.T) {
		var cluster Cluster
		require.NoError(t, json.Unmarshal([]byte(`{"projectId":"proj","keyIdentifier":""}`), &cluster))
		payload, err := json.Marshal(cluster)
		require.NoError(t, err)
		checkClusterKeyIdentifierWire(t, payload, conv.StringPtr(""))
	})
}

func TestClientCreateClusterKeyIdentifierCompatibility(t *testing.T) {
	type request struct {
		method string
		path   string
		body   []byte
	}
	requests := make(chan request, 4)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		requests <- request{method: r.Method, path: r.URL.Path, body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":{"clusterId":"in01-test"}}`))
	}))
	defer server.Close()
	c, err := NewClient(WithBaseUrl(server.URL), WithApiKey("test"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		path string
		call func(CreateClusterParams) (*CreateClusterResponse, error)
	}{
		{name: "create", path: "/clusters/create", call: c.CreateCluster},
		{name: "dedicated", path: "/clusters/createDedicated", call: c.CreateDedicatedCluster},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			key := "legacy-key"
			params := CreateClusterParams{ProjectId: "proj", RegionId: "aws-us-west-2", AwsCseKeyArn: &key}
			got, err := tc.call(params)
			require.NoError(t, err)
			require.Equal(t, "in01-test", got.ClusterId)
			require.Equal(t, before+1, calls.Load())
			req := <-requests
			require.Equal(t, http.MethodPost, req.method)
			require.Equal(t, tc.path, req.path)
			checkClusterKeyIdentifierWire(t, req.body, &key)

			params.KeyIdentifier = conv.StringPtr("different-canonical-key")
			_, err = tc.call(params)
			require.Error(t, err)
			require.NotContains(t, err.Error(), key)
			require.NotContains(t, err.Error(), *params.KeyIdentifier)
			require.Equal(t, before+1, calls.Load(), "conflicting keys must fail before sending HTTP")
		})
	}
}

func TestClientReadClusterKeyIdentifierCompatibility(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/clusters/in01-test":
			_, _ = w.Write([]byte(`{"code":0,"data":{"clusterId":"in01-test","projectId":"proj","clusterName":"encrypted","status":"RUNNING","cuSize":4,"labels":{"env":"test"},"keyIdentifier":"key"}}`))
		case "/clusters":
			_, _ = w.Write([]byte(`{"code":0,"data":{"count":3,"currentPage":1,"pageSize":10,"clusters":[{"clusterId":"in01-test","keyIdentifier":"key"},{"clusterId":"in01-omitted"},{"clusterId":"in01-null","keyIdentifier":null}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := NewClient(WithBaseUrl(server.URL), WithApiKey("test"))
	require.NoError(t, err)
	cluster, err := c.DescribeCluster("in01-test")
	require.NoError(t, err)
	require.Equal(t, conv.StringPtr("key"), cluster.KeyIdentifier)
	require.Equal(t, "key", cluster.AwsCseKeyArn)
	require.Equal(t, "proj", cluster.ProjectId)
	require.Equal(t, "encrypted", cluster.ClusterName)
	require.Equal(t, int64(4), cluster.CuSize)
	require.Equal(t, map[string]string{"env": "test"}, cluster.Labels)

	clusters, err := c.ListClusters()
	require.NoError(t, err)
	require.Len(t, clusters.Clusters, 3)
	require.Equal(t, 3, clusters.Count)
	require.Equal(t, conv.StringPtr("key"), clusters.Clusters[0].KeyIdentifier)
	require.Equal(t, "key", clusters.Clusters[0].AwsCseKeyArn)
	for _, cluster := range clusters.Clusters[1:] {
		require.Nil(t, cluster.KeyIdentifier)
		require.Empty(t, cluster.AwsCseKeyArn)
	}
}
