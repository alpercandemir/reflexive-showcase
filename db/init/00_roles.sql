-- Disposable local/CI database initialization:
-- Enforces mechanical schema ownership boundaries between Orders and Payments.
-- Credentials below are strictly for disposable local and CI environments.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'migrator_role') THEN
        CREATE ROLE migrator_role LOGIN PASSWORD 'migrator_dev_password';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'orders_role') THEN
        CREATE ROLE orders_role LOGIN PASSWORD 'orders_dev_password';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'payments_role') THEN
        CREATE ROLE payments_role LOGIN PASSWORD 'payments_dev_password';
    END IF;
END
$$;

-- Lock down default public privileges so modules cannot bypass schema boundaries via public.
REVOKE CREATE ON SCHEMA public FROM PUBLIC;

CREATE SCHEMA IF NOT EXISTS orders AUTHORIZATION migrator_role;
CREATE SCHEMA IF NOT EXISTS payments AUTHORIZATION migrator_role;

GRANT CONNECT ON DATABASE reflexive_showcase TO migrator_role, orders_role, payments_role;
GRANT CREATE ON DATABASE reflexive_showcase TO migrator_role;

-- Orders module gets schema usage only on `orders`, never on `payments`.
GRANT USAGE ON SCHEMA orders TO orders_role;
REVOKE ALL ON SCHEMA payments FROM orders_role;

-- Payments module gets schema usage on `payments`; `orders` usage is strictly limited
-- to explicit handoff tables granted in migrations (never `orders.orders`).
GRANT USAGE ON SCHEMA payments TO payments_role;
REVOKE ALL ON SCHEMA orders FROM payments_role;

-- Ensure migrator can manage future tables cleanly and revoke public access.
ALTER DEFAULT PRIVILEGES FOR ROLE migrator_role IN SCHEMA orders REVOKE ALL ON TABLES FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE migrator_role IN SCHEMA payments REVOKE ALL ON TABLES FROM PUBLIC;
