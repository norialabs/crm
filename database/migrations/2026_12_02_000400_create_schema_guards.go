package migrations

import (
	"context"
	"encoding/json"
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
	"workspaces":          {"ai_budget_minor", "ai_topup_minor"},
	"agents":              {"budget_minor"},
	"billing_events":      {"amount_minor"},
}

var appendOnlyTables = []string{
	"deal_stage_changes", "record_events", "automation_runs", "ai_usage", "agent_runs", "contact_consents", "data_requests", "whatsapp_template_events", "billing_events",
}

var derivedColumns = map[string]string{
	"deals.base_value_minor": `UPDATE deals SET base_value_minor = deal_base_value(workspace_id, currency, value_minor);
        IF EXISTS (SELECT 1 FROM deals WHERE base_value_minor IS DISTINCT FROM deal_base_value(workspace_id, currency, value_minor)) THEN
            RAISE EXCEPTION 'restored deal base values do not match';
        END IF`,
	"workspaces.last_quote_number": `UPDATE workspaces w SET last_quote_number =
        coalesce((SELECT max(q.number) FROM quotes q WHERE q.workspace_id = w.id), 0)`,
}

// How a rebuild carries rows from the schema being replaced (loaded into the previous schema) into
// this one. Tables and columns with the same name carry themselves. Entries describe this release's
// differences only, are harmless once production is rebuilt, and are cleared in the next change.
var (
	renamedTables   = map[string]string{} // table: its previous name
	carriedColumns  = map[string]string{} // table.column: SQL over the previous row
	droppedData     = []string{}          // previous table, or table.column, whose rows are let go
	carriedRewrites = []string{
		`UPDATE channel_connections SET provider = 'noriasms' WHERE provider = 'onfon'`,
		`UPDATE messages SET provider = 'noriasms' WHERE provider = 'onfon'`,
	} // statements run once the rows are in, triggers off
)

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

var jsonIndexes = map[string][]string{
	"agent_actions": {"arguments"},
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
	for table, columns := range jsonIndexes {
		for _, column := range columns {
			statements = append(statements, fmt.Sprintf(`CREATE INDEX %[1]s_%[2]s_gin_index ON %[1]s USING gin (workspace_id, %[2]s jsonb_path_ops)`, table, column))
		}
	}

	carry, err := carryOver()
	if err != nil {
		return err
	}
	statements = append(statements, restoreDerivedColumns(), carry)

	return execStatements(ctx, statements...)
}

func carryOver() (string, error) {
	literals := []string{}
	for _, value := range []any{renamedTables, carriedColumns, droppedData, carriedRewrites} {
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		literals = append(literals, "'"+strings.ReplaceAll(string(encoded), "'", "''")+"'")
	}

	return strings.NewReplacer(
		"{renamed}", literals[0], "{carried}", literals[1], "{dropped}", literals[2], "{rewrites}", literals[3],
	).Replace(carryOverFunction), nil
}

const carryOverFunction = `CREATE FUNCTION carry_over() RETURNS text LANGUAGE plpgsql AS $carry$
DECLARE
    renamed CONSTANT jsonb := {renamed};
    carried CONSTANT jsonb := {carried};
    dropped CONSTANT text[] := ARRAY(SELECT jsonb_array_elements_text({dropped}));
    rewrites CONSTANT jsonb := {rewrites};
    target record;
    sequence_row record;
    source text;
    column_name text;
    expression text;
    columns text[];
    expressions text[];
    same text[];
    keys text[];
    accounted text[] := '{}';
    added text[] := '{}';
    new_tables text[] := '{}';
    copied int := 0;
    total bigint := 0;
    difference bigint;
    statement text;
    missing text;
BEGIN
    IF current_setting('session_replication_role') <> 'replica' THEN
        RAISE EXCEPTION 'carry_over needs session_replication_role = replica';
    END IF;
    IF to_regnamespace('previous') IS NULL THEN
        RAISE EXCEPTION 'there is no previous schema to carry rows from';
    END IF;

    FOR target IN SELECT c.relname AS name FROM pg_class c
        WHERE c.relnamespace = 'public'::regnamespace AND c.relkind = 'r' AND c.relname <> 'migrations' ORDER BY 1
    LOOP
        source := coalesce(renamed ->> target.name, target.name);
        IF to_regclass(format('previous.%I', source)) IS NULL THEN
            new_tables := new_tables || target.name;
            CONTINUE;
        END IF;

        EXECUTE format('SELECT count(*) FROM public.%I', target.name) INTO difference;
        IF difference <> 0 THEN
            RAISE EXCEPTION 'public.% already has rows before the carry over', target.name;
        END IF;

        columns := '{}';
        expressions := '{}';
        same := '{}';
        FOR column_name IN SELECT a.attname FROM pg_attribute a
            WHERE a.attrelid = format('public.%I', target.name)::regclass AND a.attnum > 0 AND NOT a.attisdropped
              AND a.attgenerated = '' ORDER BY a.attnum
        LOOP
            expression := carried ->> (target.name || '.' || column_name);
            IF expression IS NOT NULL THEN
                accounted := accounted || ARRAY(SELECT source || '.' || a.attname FROM pg_attribute a
                    WHERE a.attrelid = format('previous.%I', source)::regclass AND a.attnum > 0 AND NOT a.attisdropped
                      AND expression ~ ('\m' || a.attname || '\M'));
            ELSIF EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = format('previous.%I', source)::regclass
                AND a.attname = column_name AND a.attnum > 0 AND NOT a.attisdropped) THEN
                expression := quote_ident(column_name);
                accounted := accounted || (source || '.' || column_name);
                same := same || column_name;
            ELSE
                added := added || (target.name || '.' || column_name);
                CONTINUE;
            END IF;
            columns := columns || quote_ident(column_name);
            expressions := expressions || expression;
        END LOOP;

        IF cardinality(columns) = 0 THEN
            RAISE EXCEPTION 'public.% shares no column with previous.%', target.name, source;
        END IF;
        EXECUTE format('INSERT INTO public.%I (%s) OVERRIDING SYSTEM VALUE SELECT %s FROM previous.%I',
            target.name, array_to_string(columns, ', '), array_to_string(expressions, ', '), source);
        GET DIAGNOSTICS difference = ROW_COUNT;
        total := total + difference;
        copied := copied + 1;

        EXECUTE format('SELECT (SELECT count(*) FROM public.%I) - (SELECT count(*) FROM previous.%I)', target.name, source)
            INTO difference;
        IF difference <> 0 THEN
            RAISE EXCEPTION 'public.% has % rows fewer or more than previous.%', target.name, difference, source;
        END IF;

        keys := ARRAY(SELECT k FROM unnest(ARRAY['workspace_id', 'currency', 'status']) k WHERE k = ANY(same));
        FOR column_name IN SELECT a.attname FROM pg_attribute a
            WHERE a.attrelid = format('public.%I', target.name)::regclass AND a.attname = ANY(same)
              AND a.attname LIKE '%\_minor' AND a.atttypid IN ('bigint'::regtype, 'integer'::regtype)
        LOOP
            statement := format('SELECT %s sum(%I) FROM %%s.%%I %s',
                CASE WHEN cardinality(keys) > 0 THEN array_to_string(keys, ', ') || ',' ELSE '' END, column_name,
                CASE WHEN cardinality(keys) > 0 THEN 'GROUP BY ' || array_to_string(keys, ', ') ELSE '' END);
            EXECUTE format('SELECT count(*) FROM ((%s EXCEPT %s) UNION ALL (%s EXCEPT %s)) d',
                format(statement, 'public', target.name), format(statement, 'previous', source),
                format(statement, 'previous', source), format(statement, 'public', target.name)) INTO difference;
            IF difference <> 0 THEN
                RAISE EXCEPTION 'money totals of public.%.% differ from previous.%', target.name, column_name, source;
            END IF;
        END LOOP;
    END LOOP;

    SELECT string_agg(name, ', ' ORDER BY name) INTO missing FROM (
        SELECT c.relname || '.' || a.attname AS name FROM pg_class c
        JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        WHERE c.relnamespace = 'previous'::regnamespace AND c.relkind = 'r'
          AND NOT c.relname = ANY(dropped) AND NOT (c.relname || '.' || a.attname) = ANY(dropped)
          AND NOT (c.relname || '.' || a.attname) = ANY(accounted)
    ) m;
    IF missing IS NOT NULL THEN
        RAISE EXCEPTION 'rows in % have nowhere to go: name them in renamedTables or carriedColumns, or let them go in droppedData', missing;
    END IF;

    FOR statement IN SELECT jsonb_array_elements_text(rewrites) LOOP
        EXECUTE statement;
    END LOOP;
    PERFORM restore_derived_columns(added);

    FOR sequence_row IN SELECT c.relname AS name, a.attname AS col, pg_get_serial_sequence(format('public.%I', c.relname), a.attname) AS seq
        FROM pg_class c JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
        WHERE c.relnamespace = 'public'::regnamespace AND c.relkind = 'r'
          AND pg_get_serial_sequence(format('public.%I', c.relname), a.attname) IS NOT NULL
    LOOP
        EXECUTE format('SELECT setval(%L, coalesce((SELECT max(%I) FROM public.%I), 0) + 1, false)', sequence_row.seq, sequence_row.col, sequence_row.name);
    END LOOP;

    RETURN format('carried %s rows across %s tables; new tables: %s; new columns: %s', total, copied,
        coalesce(nullif(array_to_string(new_tables, ', '), ''), 'none'), coalesce(nullif(array_to_string(added, ', '), ''), 'none'));
END
$carry$`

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
