# DR Resource Catalog

HyperCDR discovers the resource types currently used by a single namespace
when custom backup selection is needed. The catalog is collected by Comm Agent
through Kubernetes discovery and persisted in cluster metadata as
`namespaceAPIs`.

## Loading behavior

- Moving one namespace from Select Application to Setup DR starts a background
  capability scan without blocking navigation.
- Opening DR Configuration never waits for discovery.
- Opening Custom uses the last successful catalog immediately and refreshes it
  in the background. A transient cluster API failure never changes Custom back
  to Default or discards the operator's selection.
- Multi-namespace plans use the complete backup scope and do not request a
  custom resource catalog.

Capability updates are merged by cluster and namespace. Scanning one namespace
replaces only that namespace's cached entries, including clearing stale entries
when the scan is empty; catalogs for other namespaces remain available.

Comm Agent uses a bounded eight-worker discovery scan. Its Kubernetes client is
configured for 50 QPS with a burst of 100 so clusters with many CRDs and
aggregated APIs do not incur client-side throttling while retaining bounded API
server load.

## Custom scope presentation

Object rules select named objects of a resource kind. An Include Object rule
shows dependencies discovered from the selected objects. The operator may
deselect individual dependencies.

Label rules match object metadata labels across kinds in the selected
namespace. Multiple labels in one rule must all match. The Matching Objects
column displays the catalog's matches as Kind/Name. The agent resolves labels
against live objects when the backup starts.

The namespace catalog reports `objectLabels` for each resource kind, keyed by
object name. An empty map means the scan found no labeled objects of that
kind. An absent or null field indicates that label data is unavailable.
