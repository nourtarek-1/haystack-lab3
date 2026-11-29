CREATE TABLE IF NOT EXISTS photos (
    id          BIGSERIAL PRIMARY KEY, -- bigserial for 64bit unique id
    replica_a   TEXT NOT NULL,        -- store container name, e.g. 'store1'
    replica_b   TEXT NOT NULL,        -- second copy, e.g. 'store2'
    deleted     BOOLEAN NOT NULL DEFAULT FALSE,  -- tombstone, see Step 5
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- IDs handed out by assign but not yet committed.
CREATE TABLE IF NOT EXISTS pending_ids (
    id          BIGINT PRIMARY KEY,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);