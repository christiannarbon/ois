package components

import (
	"reflect"
	"testing"

	"github.com/christiannarbon/ois/internal/spec"
)

const endpointsSpec = `apiVersion: ois/v1alpha1
project: demo
components:
  storage: {}
profiles:
  prod:
    target: kubernetes
    context: prod-admin
    namespace_prefix: lake-
  byo:
    target: kubernetes
    context: prod-admin
    components:
      storage:
        external:
          endpoint: https://s3.eu-west-1.amazonaws.com
          region: eu-west-1
          credentials_secret: lakehouse-s3
          buckets: {warehouse: acme-warehouse, flink: acme-flink-state}
`

func renderContext(t *testing.T, profile string) RenderContext {
	t.Helper()
	s, err := spec.Parse([]byte(endpointsSpec), "ois.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Resolve(profile)
	if err != nil {
		t.Fatal(err)
	}
	return NewRenderContext(r, map[string]string{"X": "1"})
}

func inCluster(prefix string) (StorageEndpoint, KafkaEndpoint, CatalogEndpoint, TrinoEndpoint) {
	return StorageEndpoint{
		Endpoint:    "http://rustfs." + prefix + "storage.svc.cluster.local:9000",
		Region:      "us-east-1",
		PathStyle:   true,
		Buckets:     Buckets{Warehouse: "warehouse", Flink: "flink"},
		Credentials: SecretRef{Namespace: "storage", Name: "ois-storage-credentials"},
	}, KafkaEndpoint{
		Bootstrap: "ois-kafka-bootstrap." + prefix + "ingestion.svc.cluster.local:9092",
		Security:  "PLAINTEXT",
	}, CatalogEndpoint{
		URI:       "http://polaris." + prefix + "catalog.svc.cluster.local:8181/api/catalog",
		Warehouse: "warehouse",
		Realm:     "ois",
		Scope:     "PRINCIPAL_ROLE:ALL",
		Engines: map[string]SecretRef{
			"flink":   {Namespace: "processing", Name: "ois-catalog-flink"},
			"trino":   {Namespace: "query", Name: "ois-catalog-trino"},
			"dagster": {Namespace: "orchestration", Name: "ois-catalog-dagster"},
		},
	}, TrinoEndpoint{
		Host:    "trino." + prefix + "query.svc.cluster.local",
		Port:    8080,
		Catalog: "lakehouse",
	}
}

func TestEndpoints(t *testing.T) {
	cases := []struct{ profile, prefix string }{
		{"dev", ""},
		{"prod", "lake-"},
		// external: is not supported yet; deploy refuses it, the resolvers stay in-cluster.
		{"byo", ""},
	}
	for _, c := range cases {
		t.Run(c.profile, func(t *testing.T) {
			rc := renderContext(t, c.profile)
			storage, kafka, catalog, trino := inCluster(c.prefix)
			if got := rc.Storage(); !reflect.DeepEqual(got, storage) {
				t.Errorf("Storage()\n got  %+v\n want %+v", got, storage)
			}
			if got := rc.Kafka(); !reflect.DeepEqual(got, kafka) {
				t.Errorf("Kafka()\n got  %+v\n want %+v", got, kafka)
			}
			if got := rc.Catalog(); !reflect.DeepEqual(got, catalog) {
				t.Errorf("Catalog()\n got  %+v\n want %+v", got, catalog)
			}
			if got := rc.Trino(); !reflect.DeepEqual(got, trino) {
				t.Errorf("Trino()\n got  %+v\n want %+v", got, trino)
			}
		})
	}
}

func TestEndpointsReturnFreshValues(t *testing.T) {
	rc := renderContext(t, "dev")
	rc.Catalog().Engines["flink"] = SecretRef{Name: "changed"}
	if got := rc.Catalog().Engines["flink"].Name; got != "ois-catalog-flink" {
		t.Fatalf("a caller changed the shared engines map: %s", got)
	}
	sp := rc.StorageSecretFor("trino", "query")
	sp.CopyFrom.Name = "changed"
	if got := rc.Storage().Credentials.Name; got != "ois-storage-credentials" {
		t.Fatalf("a caller changed the storage credentials: %s", got)
	}
}

func TestStorageSecretFor(t *testing.T) {
	for _, profile := range []string{"dev", "prod"} {
		got := renderContext(t, profile).StorageSecretFor("trino", "query")
		want := SecretSpec{
			Label:     "S3 (trino)",
			Namespace: "query",
			Name:      "ois-storage-trino",
			Keys:      []string{"access-key", "secret-key"},
			CopyFrom:  &SecretRef{Namespace: "storage", Name: "ois-storage-credentials"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got  %+v\n want %+v", profile, got, want)
		}
	}
}

func TestRenderContext(t *testing.T) {
	rc := renderContext(t, "prod")
	if rc.Spec == nil || rc.Spec.Profile.Name != "prod" || rc.Profile.Name != "prod" {
		t.Fatalf("profile not carried: %+v", rc.Profile)
	}
	if rc.Namespace("storage") != "lake-storage" || rc.Tier() != spec.TierProduction || rc.Versions["X"] != "1" {
		t.Fatalf("namespace %s, tier %s, versions %v", rc.Namespace("storage"), rc.Tier(), rc.Versions)
	}
	if dev := renderContext(t, "dev"); dev.Namespace("storage") != "storage" || dev.Tier() != spec.TierDev {
		t.Fatalf("dev: namespace %s, tier %s", dev.Namespace("storage"), dev.Tier())
	}
}
