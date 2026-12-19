CREATE TABLE IF NOT EXISTS invites (
  digest text PRIMARY KEY, expires timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
  id uuid PRIMARY KEY, digest text UNIQUE NOT NULL, revoked boolean DEFAULT false NOT NULL
);
CREATE TABLE IF NOT EXISTS vehicles (
  id uuid PRIMARY KEY, body jsonb NOT NULL
);
CREATE SEQUENCE IF NOT EXISTS changes;
CREATE TABLE IF NOT EXISTS recordings (
  id uuid PRIMARY KEY, device uuid NOT NULL REFERENCES devices, vehicle uuid NOT NULL REFERENCES vehicles,
  meta jsonb NOT NULL, hashes jsonb, revision bigint UNIQUE
);
CREATE TABLE IF NOT EXISTS parts (
  recording uuid REFERENCES recordings, part integer, digest text NOT NULL, payload bytea NOT NULL,
  PRIMARY KEY (recording,part)
);
CREATE TABLE IF NOT EXISTS measurements (
  recording uuid REFERENCES recordings, part integer NOT NULL, ordinal integer NOT NULL,
  t bigint NOT NULL, key text NOT NULL, value double precision NOT NULL,
  PRIMARY KEY(recording,part,ordinal)
);
CREATE INDEX IF NOT EXISTS series ON measurements(recording,key,t);
CREATE OR REPLACE VIEW readings AS
 SELECT r.vehicle, r.device, m.* FROM measurements m JOIN recordings r ON m.recording=r.id
 WHERE r.revision IS NOT NULL;
