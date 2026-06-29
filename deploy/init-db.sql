-- Create the per-service databases. The default `conduit` database/user is
-- provisioned by the Postgres image env vars; we add the other two here.
CREATE DATABASE accounts;
CREATE DATABASE ledger;
CREATE DATABASE users;
GRANT ALL PRIVILEGES ON DATABASE accounts TO conduit;
GRANT ALL PRIVILEGES ON DATABASE ledger TO conduit;
GRANT ALL PRIVILEGES ON DATABASE users TO conduit;
