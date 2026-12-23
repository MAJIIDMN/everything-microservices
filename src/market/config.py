from datetime import timedelta

from pydantic import Field, SecretStr
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    """Read from the environment or .env. A missing value stops the start."""

    model_config = SettingsConfigDict(env_prefix="MARKET_", env_file=".env", extra="ignore")

    database_url: str
    db_pool_size: int = Field(default=20, ge=1)
    token_secret: SecretStr = Field(min_length=32)
    registrations_per_address: int = Field(default=20, ge=1, description="In 15 minutes")
    time_to_pay: timedelta = Field(default=timedelta(minutes=30), gt=timedelta())
    provider_url: str
    webhook_secret: SecretStr = Field(min_length=32)
    # Longer than a call to the provider may take, or an attempt could be closed while it starts.
    check_payments_after: timedelta = Field(default=timedelta(minutes=2), ge=timedelta(seconds=10))
