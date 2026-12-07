package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Follow enabled virtual edges once per model. Callers supply the anchor and
// retain the account on every hop, including the final provider-model join.
const virtualReachable = `
	UNION
	SELECT child.id, child.account_id
	FROM reachable r JOIN virtual_model_targets t ON t.virtual_model_id=r.id AND t.account_id=r.account_id
	JOIN virtual_models child ON child.id=t.target_virtual_model_id AND child.account_id=r.account_id
	WHERE t.enabled=1
`

const reachableRealTargets = `
	FROM reachable r JOIN virtual_model_targets t ON t.virtual_model_id=r.id AND t.account_id=r.account_id
	JOIN provider_models m ON m.id=t.provider_model_id AND m.account_id=r.account_id
	JOIN providers p ON p.id=m.provider_id AND p.account_id=r.account_id
	WHERE t.enabled=1 AND m.available=1 AND p.enabled=1
`

// Used with virtual_models aliased as v in the outer query.
const virtualHasAvailableTarget = `EXISTS (
	WITH RECURSIVE reachable(id, account_id) AS (SELECT v.id,v.account_id` + virtualReachable + `)
	SELECT 1` + reachableRealTargets + `
)`

type VirtualTargetOption struct {
	ID        string `json:"id"`
	Name      string `json:"canonical_model_id"`
	Blocked   string `json:"blocked,omitempty"`
	Available bool   `json:"available"`
}

// VirtualTargetOptions computes which candidates can reach the edited model.
// Include disabled edges so every saved graph stays acyclic.
func (s *Scope) VirtualTargetOptions(ctx context.Context, editedID string) ([]VirtualTargetOption, error) {
	return s.virtualTargetOptions(ctx, editedID, true)
}

func (s *Scope) virtualTargetOptions(ctx context.Context, editedID string, includeAvailability bool) ([]VirtualTargetOption, error) {
	availabilitySQL := "0"
	if includeAvailability {
		availabilitySQL = virtualHasAvailableTarget
	}
	rows, err := s.q.QueryContext(ctx, `
	SELECT v.id,g.name||'/'||v.name,coalesce(t.virtual_model_id,''),`+availabilitySQL+`
	FROM virtual_models v JOIN virtual_provider_groups g ON g.id=v.virtual_group_id AND g.account_id=v.account_id
	LEFT JOIN virtual_model_targets t ON t.target_virtual_model_id=v.id AND t.account_id=v.account_id
	WHERE v.account_id=? ORDER BY g.name,v.name,t.virtual_model_id`, s.accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	options := []VirtualTargetOption{}
	names := map[string]string{}
	parents := map[string][]string{}
	for rows.Next() {
		var option VirtualTargetOption
		var parent string
		if err := rows.Scan(&option.ID, &option.Name, &parent, &option.Available); err != nil {
			return nil, err
		}
		if _, seen := names[option.ID]; !seen {
			options = append(options, option)
			names[option.ID] = option.Name
		}
		if parent != "" {
			parents[option.ID] = append(parents[option.ID], parent)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, exists := names[editedID]; !exists {
		return options, nil
	}
	next := map[string]string{editedID: ""}
	queue := []string{editedID}
	for i := 0; i < len(queue); i++ {
		child := queue[i]
		for _, parent := range parents[child] {
			if _, seen := next[parent]; !seen {
				next[parent] = child
				queue = append(queue, parent)
			}
		}
	}
	for i, option := range options {
		if _, blocked := next[option.ID]; blocked {
			path := []string{names[editedID]}
			for model := option.ID; model != ""; model = next[model] {
				path = append(path, names[model])
			}
			options[i].Blocked = strings.Join(path, " → ")
		}
	}
	return options, nil
}

func (s *Scope) virtualPrimary(ctx context.Context, target VirtualTargetInput) (provider, model sql.NullString, err error) {
	if target.ProviderModelID == "" {
		return
	}
	err = s.q.QueryRowContext(ctx, `SELECT provider_id,id FROM provider_models WHERE id=? AND account_id=?`, target.ProviderModelID, s.accountID).Scan(&provider, &model)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrVirtualTargetNotFound
	}
	return
}

type virtualEdge struct {
	child  string
	realID string
}

// Shared subroutes and real targets are visited once, at their first
// position in the depth-first traversal.
func walkVirtualTargets(root string, graph map[string][]virtualEdge, visit func(string)) {
	seenVirtual := map[string]bool{}
	seenReal := map[string]bool{}
	var expand func(string)
	expand = func(modelID string) {
		if seenVirtual[modelID] {
			return
		}
		seenVirtual[modelID] = true
		for _, target := range graph[modelID] {
			if target.child != "" {
				expand(target.child)
			} else if !seenReal[target.realID] {
				seenReal[target.realID] = true
				visit(target.realID)
			}
		}
	}
	expand(root)
}
