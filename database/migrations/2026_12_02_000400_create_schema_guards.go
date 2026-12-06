package migrations

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.laravel.com/schema"
)

var amountColumns = map[string][]string{
	"products":            {"price_minor"},
	"deals":               {"value_minor", "base_value_minor"},
	"deal_products":       {"unit_price_minor"},
	"commissions":         {"base_minor", "amount_minor"},
	"quotes":              {"subtotal_minor", "discount_minor", "tax_minor", "total_minor"},
	"quote_lines":         {"unit_price_minor", "total_minor"},
	"quotas":              {"amount_minor"},
	"deal_registrations":  {"estimated_value_minor"},
	"custom_field_values": {"minor_value"},
	"workspaces":          {"ai_budget_minor"},
	"agents":              {"budget_minor"},
}

var appendOnlyTables = []string{
	"deal_stage_changes", "record_events", "automation_runs", "ai_usage", "agent_runs", "contact_consents", "data_requests",
}

var derivedColumns = map[string]string{
	"deals.base_value_minor": `UPDATE deals SET base_value_minor = deal_base_value(workspace_id, currency, value_minor);
        IF EXISTS (SELECT 1 FROM deals WHERE base_value_minor IS DISTINCT FROM deal_base_value(workspace_id, currency, value_minor)) THEN
            RAISE EXCEPTION 'restored deal base values do not match';
        END IF`,
	"workspaces.last_quote_number": `UPDATE workspaces w SET last_quote_number =
        coalesce((SELECT max(q.number) FROM quotes q WHERE q.workspace_id = w.id), 0)`,
}

var searchIndexes = map[string]string{
	"companies":        `name || ' ' || coalesce(website, '') || ' ' || coalesce(email, '')`,
	"contacts":         `first_name || ' ' || coalesce(last_name, '') || ' ' || coalesce(email, '') || ' ' || coalesce(phone, '')`,
	"deals":            `title`,
	"partners":         `name`,
	"products":         `name || ' ' || code`,
	"activities":       `subject`,
	"messages":         `coalesce(subject, '') || ' ' || coalesce(snippet, '')`,
	"objects":          `name`,
	"knowledge_chunks": `content`,
}

func createSchemaGuards(ctx context.Context) error {
	statements := []string{
		`CREATE EXTENSION IF NOT EXISTS pg_trgm`,
		`CREATE EXTENSION IF NOT EXISTS btree_gin`,
		`CREATE FUNCTION reject_append_only_change() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'DELETE' AND OLD.workspace_id::text = current_setting('app.purging_workspace', true) THEN
                RETURN OLD;
            END IF;
            RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
        END
    $$`,
		`CREATE FUNCTION reject_settled_amount_change() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF (NEW.base_minor, NEW.rate_bps, NEW.amount_minor, NEW.currency)
                IS DISTINCT FROM (OLD.base_minor, OLD.rate_bps, OLD.amount_minor, OLD.currency) THEN
                RAISE EXCEPTION 'commission amounts are immutable; void it and accrue a new one'
                    USING ERRCODE = 'restrict_violation';
            END IF;
            RETURN NEW;
        END
    $$`,
		`CREATE TRIGGER commissions_amounts_immutable BEFORE UPDATE ON commissions
        FOR EACH ROW EXECUTE FUNCTION reject_settled_amount_change()`,
	}

	for table, columns := range amountColumns {
		if err := schema.Alter(ctx, table, func(blueprint *schema.Blueprint) {
			for _, column := range columns {
				blueprint.Check(table+"_"+column+"_bounds", column+" BETWEEN 0 AND 1000000000000000")
			}
		}); err != nil {
			return err
		}
	}
	for _, table := range appendOnlyTables {
		statements = append(statements, fmt.Sprintf(
			`CREATE TRIGGER %[1]s_append_only BEFORE UPDATE OR DELETE ON %[1]s FOR EACH ROW EXECUTE FUNCTION reject_append_only_change()`, table))
	}
	for table, expression := range searchIndexes {
		statements = append(statements, fmt.Sprintf(`CREATE INDEX %[1]s_search_index ON %[1]s USING gin (workspace_id, (%[2]s) gin_trgm_ops)`, table, expression))
	}

	statements = append(statements, restoreDerivedColumns())

	return execStatements(ctx, statements...)
}

func restoreDerivedColumns() string {
	columns := make([]string, 0, len(derivedColumns))
	for column := range derivedColumns {
		columns = append(columns, column)
	}
	sort.Strings(columns)

	var body strings.Builder
	for _, column := range columns {
		fmt.Fprintf(&body, "IF '%s' = ANY(restored) THEN\n%s;\nEND IF;\n", column, derivedColumns[column])
	}

	return fmt.Sprintf(`CREATE FUNCTION restore_derived_columns(restored text[]) RETURNS void LANGUAGE plpgsql AS $$
        BEGIN
        %s
        END
    $$`, body.String())
}
