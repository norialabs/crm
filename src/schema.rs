use laravel::db::schema::{Blueprint, ColumnDefinition, ForeignKeyDefinition};
use laravel::db::sqlx::AssertSqlSafe;
use laravel::db::{self, AnyTransaction};

pub trait TableExt {
    fn uuid_id(&mut self) -> &mut ColumnDefinition;
    fn workspace_id(&mut self) -> &mut ForeignKeyDefinition;
    fn required_timestamps(&mut self);
    fn workspace_key(&mut self);
}

impl TableExt for Blueprint {
    fn uuid_id(&mut self) -> &mut ColumnDefinition {
        self.uuid("id").primary().default(db::raw!("uuidv7()"))
    }

    fn workspace_id(&mut self) -> &mut ForeignKeyDefinition {
        self.foreign_uuid("workspace_id")
            .references("workspaces")
            .cascade_on_delete()
    }

    fn required_timestamps(&mut self) {
        self.timestamp("created_at");
        self.timestamp("updated_at");
    }

    fn workspace_key(&mut self) {
        self.unique(["workspace_id", "id"]);
    }
}

pub async fn exec(tx: &mut AnyTransaction<'_>, sql: &str) -> laravel::Result<()> {
    tx.query(AssertSqlSafe(sql.to_owned())).statement().await?;
    Ok(())
}

pub async fn extension(tx: &mut AnyTransaction<'_>, name: &str) -> laravel::Result<()> {
    exec(tx, &format!("CREATE EXTENSION IF NOT EXISTS {name}")).await
}

pub async fn unique_index(
    tx: &mut AnyTransaction<'_>,
    name: &str,
    table: &str,
    expr: &str,
    filter: Option<&str>,
) -> laravel::Result<()> {
    let sql = match filter {
        Some(where_clause) => format!("CREATE UNIQUE INDEX {name} ON {table} ({expr}) WHERE {where_clause}"),
        None => format!("CREATE UNIQUE INDEX {name} ON {table} ({expr})"),
    };
    exec(tx, &sql).await
}

pub async fn index(
    tx: &mut AnyTransaction<'_>,
    name: &str,
    table: &str,
    expr: &str,
    filter: Option<&str>,
) -> laravel::Result<()> {
    let sql = match filter {
        Some(where_clause) => format!("CREATE INDEX {name} ON {table} ({expr}) WHERE {where_clause}"),
        None => format!("CREATE INDEX {name} ON {table} ({expr})"),
    };
    exec(tx, &sql).await
}

pub async fn trigram_index(tx: &mut AnyTransaction<'_>, name: &str, table: &str, expr: &str) -> laravel::Result<()> {
    exec(
        tx,
        &format!("CREATE INDEX {name} ON {table} USING gin (workspace_id, ({expr}) gin_trgm_ops)"),
    )
    .await
}

pub async fn foreign_set_null(
    tx: &mut AnyTransaction<'_>,
    table: &str,
    column: &str,
    ref_table: &str,
    ref_column: &str,
) -> laravel::Result<()> {
    exec(
        tx,
        &format!(
            "ALTER TABLE {table} ADD CONSTRAINT {table}_{column}_foreign \
             FOREIGN KEY (workspace_id, {column}) \
             REFERENCES {ref_table} (workspace_id, {ref_column}) \
             ON DELETE SET NULL ({column})"
        ),
    )
    .await
}

pub async fn check(tx: &mut AnyTransaction<'_>, table: &str, name: &str, expr: &str) -> laravel::Result<()> {
    exec(tx, &format!("ALTER TABLE {table} ADD CONSTRAINT {name} CHECK ({expr})")).await
}

pub async fn bound_minor(tx: &mut AnyTransaction<'_>, table: &str, column: &str) -> laravel::Result<()> {
    check(
        tx,
        table,
        &format!("{table}_{column}_bounds"),
        &format!("{column} BETWEEN 0 AND 1000000000000000"),
    )
    .await
}

pub async fn append_only(tx: &mut AnyTransaction<'_>, table: &str) -> laravel::Result<()> {
    exec(
        tx,
        &format!(
            "CREATE TRIGGER {table}_append_only BEFORE UPDATE OR DELETE ON {table} \
             FOR EACH ROW EXECUTE FUNCTION reject_append_only_change()"
        ),
    )
    .await
}

pub async fn convert_table_timestamps_to_tz(tx: &mut AnyTransaction<'_>, table: &str) -> laravel::Result<()> {
    exec(
        tx,
        &format!(
            r#"DO $$
            DECLARE
                col record;
            BEGIN
                FOR col IN
                    SELECT column_name
                    FROM information_schema.columns
                    WHERE table_schema = 'public'
                      AND table_name = '{table}'
                      AND data_type = 'timestamp without time zone'
                LOOP
                    EXECUTE format(
                        'ALTER TABLE %I ALTER COLUMN %I TYPE timestamptz',
                        '{table}',
                        col.column_name
                    );
                END LOOP;
            END $$"#
        ),
    )
    .await
}

pub async fn convert_timestamps_to_tz(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    exec(
        tx,
        r#"DO $$
        DECLARE
            col record;
        BEGIN
            FOR col IN
                SELECT c.table_name, c.column_name
                FROM information_schema.columns c
                JOIN information_schema.tables t USING (table_schema, table_name)
                WHERE c.table_schema = 'public'
                  AND t.table_type = 'BASE TABLE'
                  AND c.table_name <> 'migrations'
                  AND c.data_type = 'timestamp without time zone'
            LOOP
                EXECUTE format(
                    'ALTER TABLE %I ALTER COLUMN %I TYPE timestamptz',
                    col.table_name,
                    col.column_name
                );
            END LOOP;
        END $$"#,
    )
    .await
}

pub mod rls {
    use laravel::db::AnyTransaction;

    use super::exec;

    pub async fn protect(tx: &mut AnyTransaction<'_>, table: &str) -> laravel::Result<()> {
        exec(tx, &format!("ALTER TABLE {table} ENABLE ROW LEVEL SECURITY")).await?;
        exec(tx, &format!("ALTER TABLE {table} FORCE ROW LEVEL SECURITY")).await?;
        policy(
            tx,
            table,
            &format!("{table}_workspace"),
            "USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())",
        )
        .await
    }

    pub async fn protect_many(tx: &mut AnyTransaction<'_>, tables: &[&str]) -> laravel::Result<()> {
        for table in tables {
            protect(tx, table).await?;
        }
        Ok(())
    }

    pub async fn restrict_visibility(
        tx: &mut AnyTransaction<'_>,
        table: &str,
        owner_column: &str,
    ) -> laravel::Result<()> {
        policy(
            tx,
            table,
            &format!("{table}_visible"),
            &format!("AS RESTRICTIVE FOR SELECT USING (app_can_see({owner_column}))"),
        )
        .await
    }

    pub async fn policy(tx: &mut AnyTransaction<'_>, table: &str, name: &str, clause: &str) -> laravel::Result<()> {
        exec(tx, &format!("CREATE POLICY {name} ON {table} {clause}")).await
    }
}
