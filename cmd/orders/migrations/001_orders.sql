create table orders (
    id bigserial primary key,
    item text not null,
    amount_cents bigint not null,
    created_at timestamptz not null default now()
);
