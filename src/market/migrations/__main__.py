from market.config import Settings
from market.migrations import upgrade

upgrade(Settings().database_url)
