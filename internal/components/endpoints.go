package components

import "github.com/christiannarbon/ois/internal/creds"

// The resolvers below are the only place a component learns another component's address,
// buckets or Secret names. They return in-cluster values built through rc.Namespace, so a
// profile's namespace prefix reaches every DNS name. Secret references keep BASE
// namespaces; callers apply the prefix when they touch the cluster.

// StorageEndpoint is how consumers reach S3.
type StorageEndpoint struct {
	Endpoint    string    // "http://rustfs.<ns storage>.svc.cluster.local:9000"
	Region      string    // "us-east-1"
	PathStyle   bool      // true in-cluster
	Buckets     Buckets   // {Warehouse: "warehouse", Flink: "flink"}
	Credentials SecretRef // {Namespace: "storage", Name: "ois-storage-credentials"}; keys access-key, secret-key
	External    bool
}

type Buckets struct{ Warehouse, Flink string }

// KafkaEndpoint is how producers and Flink reach Kafka.
type KafkaEndpoint struct {
	Bootstrap   string     // "ois-kafka-bootstrap.<ns ingestion>.svc.cluster.local:9092"
	Security    string     // "PLAINTEXT" | "SASL_SSL"
	Mechanism   string     // "" for PLAINTEXT; PLAIN | SCRAM-SHA-256 | SCRAM-SHA-512
	Credentials *SecretRef // nil for PLAINTEXT; keys username, password
	External    bool
}

// CatalogEndpoint is how engines reach the Iceberg REST catalog.
type CatalogEndpoint struct {
	URI       string // "http://polaris.<ns catalog>.svc.cluster.local:8181/api/catalog"
	TokenURI  string // "" = the catalog's default <URI>/v1/oauth/tokens
	Warehouse string // "warehouse"
	Realm     string // "ois"
	Scope     string // "PRINCIPAL_ROLE:ALL"
	// Engines maps engine -> its credentials Secret, BASE namespaces:
	//   flink   -> {processing, ois-catalog-flink}
	//   trino   -> {query, ois-catalog-trino}
	//   dagster -> {orchestration, ois-catalog-dagster}
	// keys client-id, client-secret
	Engines  map[string]SecretRef
	External bool
}

// TrinoEndpoint is how Dagster/dbt and Superset reach Trino (never external).
type TrinoEndpoint struct {
	Host    string // "trino.<ns query>.svc.cluster.local"
	Port    int    // 8080
	Catalog string // "lakehouse"
}

func (rc RenderContext) svc(name, base string) string {
	return name + "." + rc.Namespace(base) + ".svc.cluster.local"
}

func (rc RenderContext) Storage() StorageEndpoint {
	return StorageEndpoint{
		Endpoint:    "http://" + rc.svc("rustfs", "storage") + ":9000",
		Region:      "us-east-1",
		PathStyle:   true,
		Buckets:     Buckets{Warehouse: "warehouse", Flink: "flink"},
		Credentials: SecretRef{Namespace: "storage", Name: creds.SecretName("storage")},
	}
}

func (rc RenderContext) Kafka() KafkaEndpoint {
	return KafkaEndpoint{
		Bootstrap: rc.svc("ois-kafka-bootstrap", "ingestion") + ":9092",
		Security:  "PLAINTEXT",
	}
}

func (rc RenderContext) Catalog() CatalogEndpoint {
	return CatalogEndpoint{
		URI:       "http://" + rc.svc("polaris", "catalog") + ":8181/api/catalog",
		Warehouse: "warehouse",
		Realm:     "ois",
		Scope:     "PRINCIPAL_ROLE:ALL",
		Engines: map[string]SecretRef{
			"flink":   {Namespace: "processing", Name: "ois-catalog-flink"},
			"trino":   {Namespace: "query", Name: "ois-catalog-trino"},
			"dagster": {Namespace: "orchestration", Name: "ois-catalog-dagster"},
		},
	}
}

func (rc RenderContext) Trino() TrinoEndpoint {
	return TrinoEndpoint{Host: rc.svc("trino", "query"), Port: 8080, Catalog: "lakehouse"}
}

// StorageSecretFor returns the SecretSpec a consumer component (catalog, flink, trino, ...)
// declares in RequiredSecrets for S3 credentials in its own base namespace, and whose Name
// it mounts. In-cluster it is a copy of the storage credentials named ois-storage-<consumer>.
func (rc RenderContext) StorageSecretFor(consumer, base string) SecretSpec {
	src := rc.Storage().Credentials
	return SecretSpec{
		Label:     "S3 (" + consumer + ")",
		Namespace: base,
		Name:      "ois-storage-" + consumer,
		Keys:      []string{"access-key", "secret-key"},
		CopyFrom:  &src,
	}
}
