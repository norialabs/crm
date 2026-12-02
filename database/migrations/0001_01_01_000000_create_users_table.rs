use laravel::db::AnyTransaction;

const STATEMENTS: &[&str] = &[
    "CREATE TABLE users (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        name varchar(128) NOT NULL,
        email varchar(256) NOT NULL,
        email_verified_at timestamptz,
        password varchar(256) NOT NULL,
        remember_token varchar(128),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX users_email_unique ON users (email)",
    "CREATE TABLE sessions (
        id varchar(128) PRIMARY KEY,
        user_id uuid REFERENCES users (id) ON DELETE CASCADE,
        ip_address varchar(64),
        user_agent text,
        payload text NOT NULL,
        last_activity timestamptz NOT NULL
    )",
    "CREATE INDEX sessions_user_id_index ON sessions (user_id)",
    "CREATE INDEX sessions_last_activity_index ON sessions (last_activity)",
];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for statement in STATEMENTS {
        tx.query(*statement).statement().await?;
    }

    Ok(())
}
