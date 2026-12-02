use laravel::db::AnyTransaction;

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.query("ALTER TABLE workspaces ADD COLUMN telegram_chat varchar(64)").statement().await?;

    Ok(())
}
