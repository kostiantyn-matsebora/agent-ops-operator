package trigger

import (
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// PathPipelineName is the route wildcard naming the Pipeline.
const PathPipelineName = "name"

// DecodePipelineResolved is the HTTP binding of GET /pipelines/{name}/resolved:
// the path's name becomes the query. The route table (still the HTTP edge's)
// runs it through the shared query processor and encodes the result.
func DecodePipelineResolved(r *http.Request) (contract.PipelineResolvedQuery, error) {
	return contract.PipelineResolvedQuery{Name: r.PathValue(PathPipelineName)}, nil
}
