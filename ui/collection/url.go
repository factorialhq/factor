package collection

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/starfederation/datastar-go/datastar"
)

// CollectionInputFromURLValues reads a collection request's URL params, the inverse of CollectionURLParams.RelativeURL.
// rootId is the collection's root unless the URL names another. The URL's query doesn't carry its root node name, so
// the caller sets it on the returned input's Query.
func CollectionInputFromURLValues[Q, C any](
	rootId string,
	values url.Values,
	displayFallback CollectionDisplayMode,
) (CollectionInput[Q, C], error) {
	query, queryErr := ParseQParam[Q](values.Get(string(CParamQ)))
	displayMode, displayErr := ParseDisplayParam(values.Get(string(CParamDisplay)), displayFallback)
	renderMode, renderErr := ParseRenderParam(values.Get(string(CParamRender)))
	urlRootId := values.Get(string(CParamRootId))
	if urlRootId != "" {
		rootId = urlRootId
	}
	patchTargetId := values.Get(string(CParamPatchTarget))
	// RelativeURL leaves out a patch target that is the root
	if patchTargetId == "" && urlRootId != "" {
		patchTargetId = rootId
	}
	return CollectionInput[Q, C]{
		Query:         query,
		DisplayMode:   displayMode,
		RootId:        rootId,
		RenderMode:    renderMode,
		PatchMode:     ParsePatchModeParam(values.Get(string(CParamPatchMode))),
		PatchTargetId: patchTargetId,
		GroupBy:       values.Get(string(CParamGroupBy)),
		SubgroupBy:    values.Get(string(CParamSubgroupBy)),
		KanbanColumn:  values.Get(string(CParamKanbanColumn)) == "true",
	}, errors.Join(queryErr, displayErr, renderErr)
}

// ParseQParam decodes the q URL param, base64 URL-encoded JSON (see CollectionURLParams.RelativeURL). Blank is the
// zero query.
func ParseQParam[Q any](raw string) (Q, error) {
	var zero, query Q
	if raw == "" {
		return zero, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return zero, fmt.Errorf("decode query param: %w", err)
	}
	if err := json.Unmarshal(decoded, &query); err != nil {
		return zero, fmt.Errorf("unmarshal query param: %w", err)
	}
	return query, nil
}

// ParseDisplayParam reads the display URL param, fallback when blank or invalid.
func ParseDisplayParam(raw string, fallback CollectionDisplayMode) (CollectionDisplayMode, error) {
	if raw == "" {
		return fallback, nil
	}
	val, err := CollectionDisplayModeString(raw)
	if err != nil {
		return fallback, err
	}
	return val, nil
}

// ParseRenderParam reads the render URL param, COLLECTION_RENDER_ALL when blank or invalid.
func ParseRenderParam(raw string) (CollectionRenderMode, error) {
	if raw == "" {
		return COLLECTION_RENDER_ALL, nil
	}
	val, err := CollectionRenderModeString(raw)
	if err != nil {
		return COLLECTION_RENDER_ALL, err
	}
	return val, nil
}

// ParsePatchModeParam reads the patch URL param, outer for anything but append or replace.
func ParsePatchModeParam(raw string) datastar.ElementPatchMode {
	switch raw {
	case "append":
		return datastar.ElementPatchModeAppend
	case "replace":
		return datastar.ElementPatchModeReplace
	default:
		return datastar.ElementPatchModeOuter
	}
}
