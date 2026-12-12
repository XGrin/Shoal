package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/XGrin/Shoal/internal/protocol"
)

type delegationRequest struct {
	protocol.DelegateParams
	Mode string `json:"mode,omitempty"`
}

// Call dispatches the same delegation tools for every adapter that exposes
// Shoal actions to its Agent. A batch returns successes and failures in input order.
func (d *DelegationTools) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	switch name {
	case "shoal_subagents_start":
		var req delegationRequest
		if err := json.Unmarshal(args, &req); err != nil {
			return "", err
		}
		receipt, err := d.start(ctx, req)
		if err != nil {
			return "", err
		}
		b, err := json.Marshal(receipt)
		return string(b), err
	case "shoal_subagents_start_many":
		var req struct {
			Requests []delegationRequest `json:"requests"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return "", err
		}
		if len(req.Requests) == 0 || len(req.Requests) > 8 {
			return "", fmt.Errorf("provide 1 to 8 subagent tasks per call")
		}
		results := make([]delegationReceipt, len(req.Requests))
		var wg sync.WaitGroup
		for i, task := range req.Requests {
			wg.Go(func() {
				receipt, err := d.start(ctx, task)
				if err != nil {
					receipt.Error = err.Error()
				}
				results[i] = receipt
			})
		}
		wg.Wait()
		b, err := json.Marshal(results)
		return string(b), err
	case "shoal_models_list":
		if d.Agents == nil {
			return "", fmt.Errorf("subagent catalog is unavailable")
		}
		var req struct {
			Provider protocol.Provider `json:"provider"`
		}
		if err := json.Unmarshal(args, &req); err != nil {
			return "", err
		}
		for _, caps := range d.Agents() {
			if !caps.Available || caps.Provider != req.Provider {
				continue
			}
			type model struct {
				ID     string   `json:"id"`
				Label  string   `json:"label"`
				Levels []string `json:"reasoningLevels,omitempty"`
			}
			models := make([]model, 0, len(caps.ModelCatalog))
			seen := make(map[string]bool)
			for _, info := range caps.ModelCatalog {
				models = append(models, model{info.ID, info.DisplayName, info.SupportedReasoningEffort})
				seen[info.ID] = true
			}
			for _, id := range caps.Models {
				if !seen[id] {
					models = append(models, model{ID: id, Label: id})
				}
			}
			b, err := json.Marshal(map[string]any{"provider": req.Provider, "models": models})
			return string(b), err
		}
		return "", fmt.Errorf("provider %q is unavailable", req.Provider)
	case "shoal_agents_list":
		if d.Agents == nil {
			return "", fmt.Errorf("subagent catalog is unavailable")
		}
		type agent struct {
			Provider        protocol.Provider         `json:"provider"`
			PermissionModes []protocol.PermissionMode `json:"permission_modes,omitempty"`
			Models          []string                  `json:"models,omitempty"`
		}
		var agents []agent
		for _, catalog := range d.Agents() {
			if catalog.Available {
				agents = append(agents, agent{
					Provider:        catalog.Provider,
					PermissionModes: catalog.EffectivePermissionModes(),
					Models:          catalog.Models,
				})
			}
		}
		b, err := json.Marshal(agents)
		return string(b), err
	default:
		return "", fmt.Errorf("unknown subagent tool %q", name)
	}
}

type delegationReceipt struct {
	Result     string                  `json:"result,omitempty"`
	ChildID    string                  `json:"child_id,omitempty"`
	Permission protocol.PermissionMode `json:"permission_mode,omitempty"`
	Note       string                  `json:"note,omitempty"`
	Error      string                  `json:"error,omitempty"`
}

func (d *DelegationTools) start(ctx context.Context, request delegationRequest) (delegationReceipt, error) {
	if request.Mode != "" && request.Mode != "async" && request.Mode != "wait" {
		return delegationReceipt{}, fmt.Errorf("mode must be async or wait")
	}
	if request.Mode == "wait" && d.Wait == nil {
		return delegationReceipt{}, fmt.Errorf("waiting unavailable")
	}
	child, err := d.Start(ctx, request.DelegateParams)
	if err != nil {
		return delegationReceipt{}, err
	}
	receipt := delegationReceipt{ChildID: child.ID, Permission: child.PermissionMode}
	if request.Mode == "wait" {
		receipt.Result, err = d.Wait(ctx, child.ID)
		return receipt, err
	}
	receipt.Note = "Running in the background. Continue other work or end your turn. Shoal will wake you with the result. Do not poll or wait."
	return receipt, nil
}
