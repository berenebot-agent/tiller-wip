package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/tiller-router/tiller-router/internal/id"
)

var (
	ErrVirtualGroupNotFound  = errors.New("store: virtual group not found")
	ErrVirtualGroupNotEmpty  = errors.New("store: virtual group has models")
	ErrVirtualModelNotFound  = errors.New("store: virtual model not found")
	ErrVirtualTargetCycle    = errors.New("virtual target would create a loop")
	ErrVirtualTargetInUse    = errors.New("virtual model is used by another route")
	ErrVirtualTargetNotFound = errors.New("store: virtual target model not found")
	ErrVirtualBindingInUse   = errors.New("store: virtual model referenced by a single client key")
)

// VirtualGroupRow is one row of the admin virtual-group list.
type VirtualGroupRow struct {
	ID         string
	Name       string
	CreatedAt  string
	UpdatedAt  string
	ModelCount int
}

// ListFilter narrows paginated virtual listings.
type ListFilter struct {
	Search string
	Limit  int
	Offset int
}

func (s *Scope) ListVirtualGroups(ctx context.Context, filter ListFilter) ([]VirtualGroupRow, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT g.id,g.name,g.created_at,g.updated_at,count(v.id) FROM virtual_provider_groups g LEFT JOIN virtual_models v ON v.virtual_group_id=g.id WHERE g.name LIKE ? AND g.account_id=? GROUP BY g.id ORDER BY g.name LIMIT ? OFFSET ?`, "%"+filter.Search+"%", s.accountID, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VirtualGroupRow{}
	for rows.Next() {
		var v VirtualGroupRow
		if err := rows.Scan(&v.ID, &v.Name, &v.CreatedAt, &v.UpdatedAt, &v.ModelCount); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CreateVirtualGroup inserts the namespace, group and default permissions.
func (s *Scope) CreateVirtualGroup(ctx context.Context, id, name string) error {
	return s.RunTx(ctx, nil, func(tx *Scope) error {
		now := now()
		if _, err := tx.q.ExecContext(ctx, `INSERT INTO namespaces(account_id,name,kind,entity_id) VALUES(?,?,'virtual',?)`, tx.accountID, name, id); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `INSERT INTO virtual_provider_groups(id,account_id,name,created_at,updated_at) VALUES(?,?,?,?,?)`, id, tx.accountID, name, now, now); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `INSERT INTO client_group_defaults(client_key_id,group_kind,group_id,new_models_enabled,updated_at,account_id) SELECT id,'virtual',?,0,?,? FROM client_keys WHERE account_id=?`, id, now, tx.accountID, tx.accountID); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `INSERT INTO catalogue_template_group_defaults(template_id,group_kind,group_id,new_models_enabled,updated_at,account_id) SELECT id,'virtual',?,0,?,? FROM catalogue_templates WHERE account_id=?`, id, now, tx.accountID, tx.accountID)
		return err
	})
}

func (s *Scope) VirtualGroupName(ctx context.Context, id string) (string, error) {
	var name string
	err := s.q.QueryRowContext(ctx, `SELECT name FROM namespaces WHERE entity_id=? AND kind='virtual' AND account_id=?`, id, s.accountID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrVirtualGroupNotFound
	}
	return name, err
}

// UpdateVirtualGroup renames a group (and its namespace) within the account.
func (s *Scope) UpdateVirtualGroup(ctx context.Context, id, name string) error {
	return s.RunTx(ctx, nil, func(tx *Scope) error {
		res, err := tx.q.ExecContext(ctx, `UPDATE namespaces SET name=? WHERE entity_id=? AND kind='virtual' AND account_id=?`, name, id, tx.accountID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrVirtualGroupNotFound
		}
		if _, err := tx.q.ExecContext(ctx, `UPDATE virtual_provider_groups SET updated_at=? WHERE id=? AND account_id=?`, now(), id, tx.accountID); err != nil {
			return err
		}
		return nil
	})
}

// DeleteVirtualGroup removes an empty group. It returns ErrVirtualGroupNotEmpty
// when the group still owns virtual models.
func (s *Scope) DeleteVirtualGroup(ctx context.Context, id string) error {
	return s.RunTx(ctx, nil, func(tx *Scope) error {
		var count int
		if err := tx.q.QueryRowContext(ctx, `SELECT count(*) FROM virtual_models WHERE virtual_group_id=? AND account_id=?`, id, tx.accountID).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return ErrVirtualGroupNotEmpty
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM client_group_defaults WHERE group_kind='virtual' AND group_id=? AND account_id=?`, id, tx.accountID); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM catalogue_template_group_defaults WHERE group_kind='virtual' AND group_id=? AND account_id=?`, id, tx.accountID); err != nil {
			return err
		}
		res, err := tx.q.ExecContext(ctx, `DELETE FROM virtual_provider_groups WHERE id=? AND account_id=?`, id, tx.accountID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrVirtualGroupNotFound
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM namespaces WHERE entity_id=? AND kind='virtual' AND account_id=?`, id, tx.accountID); err != nil {
			return err
		}
		return nil
	})
}

// VirtualModelRow is one row of the admin virtual-model list.
type VirtualModelRow struct {
	ID               string
	GroupID          string
	GroupName        string
	Name             string
	CanonicalModelID string
	RoutingMode      string
	CreatedAt        string
	UpdatedAt        string
}

func (s *Scope) ListVirtualModels(ctx context.Context, filter ListFilter) ([]VirtualModelRow, error) {
	pattern := "%" + filter.Search + "%"
	rows, err := s.q.QueryContext(ctx, `SELECT v.id,g.id,g.name,v.name,g.name||'/'||v.name,v.routing_mode,v.created_at,v.updated_at FROM virtual_models v JOIN virtual_provider_groups g ON g.id=v.virtual_group_id WHERE v.account_id=? AND g.account_id=? AND (g.name LIKE ? OR v.name LIKE ? OR g.name||'/'||v.name LIKE ? OR EXISTS(SELECT 1 FROM virtual_model_targets t JOIN provider_models m ON m.id=t.provider_model_id JOIN providers p ON p.id=m.provider_id WHERE t.virtual_model_id=v.id AND t.account_id=? AND m.account_id=? AND p.account_id=? AND (p.name LIKE ? OR m.upstream_model_id LIKE ? OR p.name||'/'||m.upstream_model_id LIKE ?)) OR EXISTS(SELECT 1 FROM virtual_model_targets t JOIN virtual_models child ON child.id=t.target_virtual_model_id AND child.account_id=t.account_id JOIN virtual_provider_groups cg ON cg.id=child.virtual_group_id AND cg.account_id=t.account_id WHERE t.virtual_model_id=v.id AND t.account_id=v.account_id AND cg.name||'/'||child.name LIKE ?)) ORDER BY g.name,v.name LIMIT ? OFFSET ?`, s.accountID, s.accountID, pattern, pattern, pattern, s.accountID, s.accountID, s.accountID, pattern, pattern, pattern, pattern, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VirtualModelRow{}
	for rows.Next() {
		var v VirtualModelRow
		if err := rows.Scan(&v.ID, &v.GroupID, &v.GroupName, &v.Name, &v.CanonicalModelID, &v.RoutingMode, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// VirtualTargetRow is one ordered target of a virtual model.
type VirtualTargetRow struct {
	ID                       string
	ProviderModelID          string
	VirtualModelID           string
	VirtualModelName         string
	ProviderID               string
	ProviderName             string
	UpstreamModelID          string
	NativeProtocol           string
	Position                 int
	Enabled                  bool
	Available                bool
	Warning                  string
	ContextLength            *int64
	MaxOutputTokens          *int64
	SupportsTools            sql.NullInt64
	SupportsVision           sql.NullInt64
	SupportsReasoning        sql.NullInt64
	SupportsStructuredOutput sql.NullInt64
	ReasoningCapabilities    sql.NullString
	InputModalities          sql.NullString
	OutputModalities         sql.NullString
}

func (s *Scope) VirtualTargets(ctx context.Context, virtualID string) ([]VirtualTargetRow, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT t.id,coalesce(t.provider_model_id,''),coalesce(child.id,''),coalesce(g.name||'/'||child.name,''),coalesce(p.id,''),coalesce(p.name,''),coalesce(m.upstream_model_id,''),coalesce(m.native_protocol,''),t.position,t.enabled,coalesce(p.enabled=1 AND m.available=1,0),CASE WHEN t.enabled=0 THEN 'Target is disabled' WHEN p.enabled=0 THEN 'Target provider is disabled' WHEN m.available=0 THEN 'Target model is retired' ELSE '' END,m.context_length,m.max_output_tokens,m.supports_tools,m.supports_vision,m.supports_reasoning,m.supports_structured_output,m.reasoning_capabilities,m.input_modalities,m.output_modalities
 FROM virtual_model_targets t
 LEFT JOIN provider_models m ON m.id=t.provider_model_id AND m.account_id=t.account_id
 LEFT JOIN providers p ON p.id=m.provider_id AND p.account_id=t.account_id
 LEFT JOIN virtual_models child ON child.id=t.target_virtual_model_id AND child.account_id=t.account_id
 LEFT JOIN virtual_provider_groups g ON g.id=child.virtual_group_id AND g.account_id=t.account_id
 WHERE t.virtual_model_id=? AND t.account_id=? AND (p.id IS NOT NULL OR g.id IS NOT NULL) ORDER BY t.position`, virtualID, s.accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VirtualTargetRow{}
	for rows.Next() {
		var v VirtualTargetRow
		var enabled, available int
		if err := rows.Scan(&v.ID, &v.ProviderModelID, &v.VirtualModelID, &v.VirtualModelName, &v.ProviderID, &v.ProviderName, &v.UpstreamModelID, &v.NativeProtocol, &v.Position, &enabled, &available, &v.Warning, &v.ContextLength, &v.MaxOutputTokens, &v.SupportsTools, &v.SupportsVision, &v.SupportsReasoning, &v.SupportsStructuredOutput, &v.ReasoningCapabilities, &v.InputModalities, &v.OutputModalities); err != nil {
			return nil, err
		}
		v.Enabled = enabled != 0
		v.Available = available != 0
		out = append(out, v)
	}
	return out, rows.Err()
}

// VirtualTargetInput is one ordered target to persist.
type VirtualTargetInput struct {
	ProviderModelID string
	VirtualModelID  string
	Enabled         bool
}

func (s *Scope) replaceVirtualTargets(ctx context.Context, virtualID string, targets []VirtualTargetInput) error {
	if _, err := s.q.ExecContext(ctx, `DELETE FROM virtual_model_targets WHERE virtual_model_id=? AND account_id=?`, virtualID, s.accountID); err != nil {
		return err
	}
	now := now()
	var options map[string]VirtualTargetOption
	for i, target := range targets {
		var realID, childID any
		if target.VirtualModelID != "" {
			if options == nil {
				candidates, err := s.virtualTargetOptions(ctx, virtualID, false)
				if err != nil {
					return err
				}
				options = make(map[string]VirtualTargetOption, len(candidates))
				for _, option := range candidates {
					options[option.ID] = option
				}
			}
			option, ok := options[target.VirtualModelID]
			if !ok {
				return ErrVirtualTargetNotFound
			}
			if option.Blocked != "" {
				return fmt.Errorf("%w: %s", ErrVirtualTargetCycle, option.Blocked)
			}
			childID = target.VirtualModelID
		} else {
			var exists int
			if err := s.q.QueryRowContext(ctx, `SELECT count(*) FROM provider_models WHERE id=? AND account_id=?`, target.ProviderModelID, s.accountID).Scan(&exists); err != nil {
				return err
			}
			if exists != 1 {
				return ErrVirtualTargetNotFound
			}
			realID = target.ProviderModelID
		}
		targetID, err := id.New()
		if err != nil {
			return err
		}
		if _, err := s.q.ExecContext(ctx, `INSERT INTO virtual_model_targets(id,account_id,virtual_model_id,provider_model_id,target_virtual_model_id,position,enabled,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, targetID, s.accountID, virtualID, realID, childID, i+1, boolInt(target.Enabled), now, now); err != nil {
			return err
		}
	}
	return nil
}

// CreateVirtualModelInput carries a validated create request. When GroupID is
// empty a new group is created from NewGroupID/GroupName.
type CreateVirtualModelInput struct {
	ID          string
	GroupID     string
	NewGroupID  string
	GroupName   string
	Name        string
	RoutingMode string
	Targets     []VirtualTargetInput
}

// CreateVirtualModel inserts a virtual model, its targets and permissions,
// optionally creating its group first.
func (s *Scope) CreateVirtualModel(ctx context.Context, in CreateVirtualModelInput) error {
	return s.RunTx(ctx, nil, func(tx *Scope) error {
		if tx.enforceLimits {
			if err := tx.EnforceVirtualModelLimit(ctx); err != nil {
				return err
			}
		}
		now := now()
		groupID := in.GroupID
		if groupID != "" {
			// The id comes from the request body: it must be one of this account's groups.
			var owned int
			if err := tx.q.QueryRowContext(ctx, `SELECT count(*) FROM virtual_provider_groups WHERE id=? AND account_id=?`, groupID, tx.accountID).Scan(&owned); err != nil {
				return err
			}
			if owned == 0 {
				return ErrVirtualGroupNotFound
			}
		}
		if groupID == "" {
			groupID = in.NewGroupID
			if _, err := tx.q.ExecContext(ctx, `INSERT INTO namespaces(account_id,name,kind,entity_id) VALUES(?,?,'virtual',?)`, tx.accountID, in.GroupName, groupID); err != nil {
				return err
			}
			if _, err := tx.q.ExecContext(ctx, `INSERT INTO virtual_provider_groups(id,account_id,name,created_at,updated_at) VALUES(?,?,?,?,?)`, groupID, tx.accountID, in.GroupName, now, now); err != nil {
				return err
			}
			if _, err := tx.q.ExecContext(ctx, `INSERT INTO client_group_defaults(client_key_id,group_kind,group_id,new_models_enabled,updated_at,account_id) SELECT id,'virtual',?,0,?,? FROM client_keys WHERE account_id=?`, groupID, now, tx.accountID, tx.accountID); err != nil {
				return err
			}
			if _, err := tx.q.ExecContext(ctx, `INSERT INTO catalogue_template_group_defaults(template_id,group_kind,group_id,new_models_enabled,updated_at,account_id) SELECT id,'virtual',?,0,?,? FROM catalogue_templates WHERE account_id=?`, groupID, now, tx.accountID, tx.accountID); err != nil {
				return err
			}
		}
		primaryProvider, primary, err := tx.virtualPrimary(ctx, in.Targets[0])
		if err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `INSERT INTO virtual_models(id,account_id,virtual_group_id,name,target_provider_id,target_provider_model_id,routing_mode,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, in.ID, tx.accountID, groupID, in.Name, primaryProvider, primary, in.RoutingMode, now, now); err != nil {
			return err
		}
		if err := tx.replaceVirtualTargets(ctx, in.ID, in.Targets); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `INSERT INTO client_model_permissions(client_key_id,model_kind,model_id,enabled,created_at,updated_at,account_id) SELECT c.id,'virtual',?,coalesce(d.new_models_enabled,0),?,?,? FROM client_keys c LEFT JOIN client_group_defaults d ON d.client_key_id=c.id AND d.group_kind='virtual' AND d.group_id=? AND d.account_id=? WHERE c.account_id=?`, in.ID, now, now, tx.accountID, groupID, tx.accountID, tx.accountID); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `INSERT INTO catalogue_template_model_permissions(template_id,model_kind,model_id,enabled,created_at,updated_at,account_id) SELECT t.id,'virtual',?,coalesce(d.new_models_enabled,0),?,?,? FROM catalogue_templates t LEFT JOIN catalogue_template_group_defaults d ON d.template_id=t.id AND d.group_kind='virtual' AND d.group_id=? AND d.account_id=? WHERE t.account_id=?`, in.ID, now, now, tx.accountID, groupID, tx.accountID, tx.accountID); err != nil {
			return err
		}
		return nil
	})
}

// VirtualModelEditable is the current state read before an update.
type VirtualModelEditable struct {
	Name             string
	TargetProviderID string
	TargetModelID    string
	RoutingMode      string
}

func (s *Scope) GetVirtualModelEditable(ctx context.Context, id string) (VirtualModelEditable, error) {
	var v VirtualModelEditable
	err := s.q.QueryRowContext(ctx, `SELECT name,coalesce(target_provider_id,''),coalesce(target_provider_model_id,''),routing_mode FROM virtual_models WHERE id=? AND account_id=?`, id, s.accountID).
		Scan(&v.Name, &v.TargetProviderID, &v.TargetModelID, &v.RoutingMode)
	if errors.Is(err, sql.ErrNoRows) {
		return VirtualModelEditable{}, ErrVirtualModelNotFound
	}
	return v, err
}

// UpdateVirtualModelInput is the update request. Only fields whose *Set flag is
// true are written; the legacy primary target columns are derived from the
// target list when targets are replaced.
type UpdateVirtualModelInput struct {
	ID             string
	Name           string
	NameSet        bool
	TargetProvider string
	TargetModel    string
	// TargetSet reports whether the legacy scalar target fields were supplied.
	TargetSet   bool
	RoutingMode string
	ModeSet     bool
	// ReplaceTargets reports whether the request supplied a target list.
	ReplaceTargets bool
	Targets        []VirtualTargetInput
}

// UpdateVirtualModel writes only the supplied virtual-model fields and, when a
// target list was supplied, replaces it. Fields the request omitted are left
// untouched, so a rename cannot revert a concurrent routing-mode or target
// change with values merged from an earlier read.
func (s *Scope) UpdateVirtualModel(ctx context.Context, in UpdateVirtualModelInput) error {
	return s.RunTx(ctx, nil, func(tx *Scope) error {
		set := "updated_at=?"
		args := []any{now()}
		if in.NameSet {
			set += ",name=?"
			args = append(args, in.Name)
		}
		if in.ReplaceTargets {
			provider, model, err := tx.virtualPrimary(ctx, in.Targets[0])
			if err != nil {
				return err
			}
			set += ",target_provider_id=?,target_provider_model_id=?"
			args = append(args, provider, model)
		} else if in.TargetSet {
			set += ",target_provider_id=?,target_provider_model_id=?"
			args = append(args, in.TargetProvider, in.TargetModel)
		}
		if in.ModeSet {
			set += ",routing_mode=?"
			args = append(args, in.RoutingMode)
		}
		args = append(args, in.ID, tx.accountID)
		res, err := tx.q.ExecContext(ctx, `UPDATE virtual_models SET `+set+` WHERE id=? AND account_id=?`, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrVirtualModelNotFound
		}
		if in.ReplaceTargets {
			return tx.replaceVirtualTargets(ctx, in.ID, in.Targets)
		}
		return nil
	})
}

// DeleteVirtualModel removes a virtual model. It returns ErrVirtualBindingInUse
// when a Single client key points at it.
func (s *Scope) DeleteVirtualModel(ctx context.Context, modelID string) error {
	return s.RunTx(ctx, nil, func(tx *Scope) error {
		var bindings int
		if err := tx.q.QueryRowContext(ctx, `SELECT count(*) FROM client_single_bindings b JOIN client_keys c ON c.id = b.client_key_id WHERE b.virtual_model_id=? AND c.key_type='single' AND b.account_id=? AND c.account_id=?`, modelID, tx.accountID, tx.accountID).Scan(&bindings); err != nil {
			return err
		}
		if bindings > 0 {
			return ErrVirtualBindingInUse
		}
		rows, err := tx.q.QueryContext(ctx, `SELECT g.name||'/'||v.name FROM virtual_model_targets t JOIN virtual_models v ON v.id=t.virtual_model_id AND v.account_id=t.account_id JOIN virtual_provider_groups g ON g.id=v.virtual_group_id AND g.account_id=v.account_id WHERE t.target_virtual_model_id=? AND t.account_id=? ORDER BY 1`, modelID, tx.accountID)
		if err != nil {
			return err
		}
		var parents []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			parents = append(parents, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(parents) > 0 {
			return fmt.Errorf("%w: %s", ErrVirtualTargetInUse, strings.Join(parents, ", "))
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM client_single_bindings WHERE virtual_model_id=? AND client_key_id IN (SELECT id FROM client_keys WHERE key_type='catalogue' AND account_id=?) AND account_id=?`, modelID, tx.accountID, tx.accountID); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM client_model_permissions WHERE model_kind='virtual' AND model_id=? AND account_id=?`, modelID, tx.accountID); err != nil {
			return err
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM catalogue_template_model_permissions WHERE model_kind='virtual' AND model_id=? AND account_id=?`, modelID, tx.accountID); err != nil {
			return err
		}
		res, err := tx.q.ExecContext(ctx, `DELETE FROM virtual_models WHERE id=? AND account_id=?`, modelID, tx.accountID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrVirtualModelNotFound
		}
		return nil
	})
}
