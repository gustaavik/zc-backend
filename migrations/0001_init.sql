-- +goose Up
create extension if not exists citext;
create extension if not exists pg_trgm;

create table media (
  id          uuid primary key default uuidv7(),
  owner_id    uuid not null,
  kind        text not null check (kind in ('image', 'video')),
  status      text not null default 'processing' check (status in ('processing', 'ready', 'failed')),
  mime        text not null,
  key         text not null,          -- original upload
  out_key     text,                   -- processed file
  poster_key  text,                   -- video poster frame
  width       int,
  height      int,
  size_bytes  bigint not null,
  attempts    int not null default 0,
  claimed_at  timestamptz,
  created_at  timestamptz not null default now()
);
create index media_processing on media (created_at) where status = 'processing';

create table users (
  id            uuid primary key default uuidv7(),
  email         citext not null unique,
  password_hash text,
  handle        citext not null unique check (handle ~ '^[A-Za-z0-9_]{3,30}$'),
  display_name  text not null check (length(display_name) between 1 and 80),
  bio           text not null default '' check (length(bio) <= 500),
  location      text not null default '' check (length(location) <= 80),
  avatar_id     uuid references media on delete set null,
  cover_id      uuid references media on delete set null,
  locale        text not null default 'da' check (locale in ('da', 'en')),
  is_admin      boolean not null default false,
  verified_at   timestamptz,
  created_at    timestamptz not null default now()
);
alter table media add foreign key (owner_id) references users on delete cascade;
create index users_name_trgm on users using gin ((handle::text || ' ' || display_name) gin_trgm_ops);

create table sessions (
  token_hash bytea primary key,
  user_id    uuid not null references users on delete cascade,
  expires_at timestamptz not null,
  created_at timestamptz not null default now()
);
create index sessions_user on sessions (user_id);

create table password_resets (
  token_hash bytea primary key,
  user_id    uuid not null references users on delete cascade,
  expires_at timestamptz not null
);

create table friendships (
  requester_id uuid not null references users on delete cascade,
  addressee_id uuid not null references users on delete cascade,
  status       text not null default 'pending' check (status in ('pending', 'accepted')),
  created_at   timestamptz not null default now(),
  primary key (requester_id, addressee_id),
  check (requester_id <> addressee_id)
);
create unique index friendships_pair on friendships (least(requester_id, addressee_id), greatest(requester_id, addressee_id));
create index friendships_addressee on friendships (addressee_id);

create table communities (
  id          uuid primary key default uuidv7(),
  slug        citext not null unique check (slug ~ '^[a-z0-9-]{3,40}$'),
  name        text not null check (length(name) between 1 and 80),
  description text not null default '' check (length(description) <= 2000),
  visibility  text not null default 'public' check (visibility in ('public', 'private')),
  owner_id    uuid not null references users on delete cascade,
  avatar_id   uuid references media on delete set null,
  cover_id    uuid references media on delete set null,
  created_at  timestamptz not null default now(),
  search      tsvector generated always as (
    to_tsvector('danish', name || ' ' || description) || to_tsvector('english', name || ' ' || description)) stored
);
create index communities_search on communities using gin (search);

create table community_members (
  community_id uuid not null references communities on delete cascade,
  user_id      uuid not null references users on delete cascade,
  role         text not null default 'member' check (role in ('owner', 'moderator', 'member')),
  status       text not null default 'active' check (status in ('active', 'pending')),
  created_at   timestamptz not null default now(),
  primary key (community_id, user_id)
);
create index community_members_user on community_members (user_id);

create table events (
  id           uuid primary key default uuidv7(),
  host_id      uuid not null references users on delete cascade,
  community_id uuid references communities on delete cascade,
  title        text not null check (length(title) between 1 and 120),
  description  text not null default '' check (length(description) <= 5000),
  location     text not null default '' check (length(location) <= 200),
  starts_at    timestamptz not null,
  ends_at      timestamptz,
  cover_id     uuid references media on delete set null,
  created_at   timestamptz not null default now(),
  search       tsvector generated always as (
    to_tsvector('danish', title || ' ' || description || ' ' || location) || to_tsvector('english', title || ' ' || description || ' ' || location)) stored,
  check (ends_at is null or ends_at >= starts_at)
);
create index events_starts on events (starts_at);
create index events_search on events using gin (search);

create table event_rsvps (
  event_id   uuid not null references events on delete cascade,
  user_id    uuid not null references users on delete cascade,
  status     text not null check (status in ('going', 'interested')),
  created_at timestamptz not null default now(),
  primary key (event_id, user_id)
);

create table posts (
  id             uuid primary key default uuidv7(),
  author_id      uuid not null references users on delete cascade,
  target_type    text not null check (target_type in ('profile', 'community', 'event')),
  target_id      uuid not null,
  body           text not null default '' check (length(body) <= 10000),
  shared_post_id uuid references posts on delete set null,
  created_at     timestamptz not null default now(),
  edited_at      timestamptz,
  deleted_at     timestamptz,
  search         tsvector generated always as (to_tsvector('danish', body) || to_tsvector('english', body)) stored
);
create index posts_target on posts (target_type, target_id, id desc) where deleted_at is null;
create index posts_author on posts (author_id, id desc) where deleted_at is null;
create index posts_shared on posts (shared_post_id) where shared_post_id is not null;
create index posts_search on posts using gin (search);

create table post_media (
  post_id  uuid not null references posts on delete cascade,
  media_id uuid not null references media on delete cascade,
  position int not null,
  primary key (post_id, media_id)
);

create table comments (
  id         uuid primary key default uuidv7(),
  post_id    uuid not null references posts on delete cascade,
  author_id  uuid not null references users on delete cascade,
  parent_id  uuid references comments on delete cascade,
  body       text not null check (length(body) between 1 and 5000),
  created_at timestamptz not null default now(),
  deleted_at timestamptz
);
create index comments_post on comments (post_id, id);

create table reactions (
  user_id      uuid not null references users on delete cascade,
  subject_type text not null check (subject_type in ('post', 'comment')),
  subject_id   uuid not null,
  kind         text not null check (kind in ('like', 'love', 'haha', 'wow', 'sad', 'angry')),
  created_at   timestamptz not null default now(),
  primary key (user_id, subject_type, subject_id)
);
create index reactions_subject on reactions (subject_type, subject_id);

create table listings (
  id          uuid primary key default uuidv7(),
  seller_id   uuid not null references users on delete cascade,
  title       text not null check (length(title) between 1 and 120),
  description text not null default '' check (length(description) <= 5000),
  price_minor bigint not null check (price_minor >= 0), -- øre / cent
  currency    text not null default 'DKK' check (currency in ('DKK', 'EUR')),
  category    text not null default 'other',
  condition   text not null default 'used' check (condition in ('new', 'like_new', 'used', 'for_parts')),
  location    text not null default '' check (length(location) <= 120),
  status      text not null default 'active' check (status in ('active', 'reserved', 'sold')),
  created_at  timestamptz not null default now(),
  search      tsvector generated always as (
    to_tsvector('danish', title || ' ' || description) || to_tsvector('english', title || ' ' || description)) stored
);
create index listings_status on listings (status, id desc);
create index listings_search on listings using gin (search);

create table listing_media (
  listing_id uuid not null references listings on delete cascade,
  media_id   uuid not null references media on delete cascade,
  position   int not null,
  primary key (listing_id, media_id)
);

create table conversations (
  id              uuid primary key default uuidv7(),
  created_at      timestamptz not null default now(),
  last_message_at timestamptz not null default now()
);

create table conversation_members (
  conversation_id uuid not null references conversations on delete cascade,
  user_id         uuid not null references users on delete cascade,
  last_read_at    timestamptz not null default now(),
  primary key (conversation_id, user_id)
);
create index conversation_members_user on conversation_members (user_id);

create table messages (
  id              uuid primary key default uuidv7(),
  conversation_id uuid not null references conversations on delete cascade,
  sender_id       uuid not null references users on delete cascade,
  body            text not null default '' check (length(body) <= 5000),
  media_id        uuid references media on delete set null,
  created_at      timestamptz not null default now()
);
create index messages_conversation on messages (conversation_id, id desc);

create table notifications (
  id           uuid primary key default uuidv7(),
  user_id      uuid not null references users on delete cascade,
  actor_id     uuid references users on delete cascade,
  kind         text not null,
  subject_type text not null,
  subject_id   uuid not null,
  created_at   timestamptz not null default now(),
  read_at      timestamptz
);
create index notifications_user on notifications (user_id, id desc);

create table reports (
  id           uuid primary key default uuidv7(),
  reporter_id  uuid not null references users on delete cascade,
  subject_type text not null check (subject_type in ('post', 'comment', 'user', 'community', 'listing', 'event', 'message')),
  subject_id   uuid not null,
  reason       text not null check (length(reason) between 1 and 1000),
  status       text not null default 'open' check (status in ('open', 'resolved', 'dismissed')),
  resolved_by  uuid references users on delete set null,
  created_at   timestamptz not null default now()
);
create index reports_open on reports (created_at) where status = 'open';

-- +goose Down
drop schema public cascade;
create schema public;
