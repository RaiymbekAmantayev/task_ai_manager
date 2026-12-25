-- Phase 6: technical specifications with immutable frozen versions

CREATE TABLE feature_specs (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id          uuid NOT NULL REFERENCES projects(id),
  number              bigint NOT NULL,
  title               text NOT NULL,
  spec_type           text NOT NULL CHECK (spec_type IN ('BUG','FEATURE','IMPROVEMENT','GENERAL','POST_INCIDENT')),
  request_id          uuid NULL REFERENCES customer_requests(id),
  task_id             uuid NULL REFERENCES tasks(id),
  current_version_id  uuid NULL,
  approved_version_id uuid NULL,
  status              text NOT NULL DEFAULT 'DRAFT',
  created_by          uuid NOT NULL REFERENCES users(id),
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, number),
  UNIQUE (project_id, id)
);
CREATE TRIGGER trg_feature_specs_updated BEFORE UPDATE ON feature_specs FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE tasks ADD CONSTRAINT fk_tasks_spec_same_project
  FOREIGN KEY (project_id, specification_id) REFERENCES feature_specs (project_id, id);
ALTER TABLE emergency_authorizations ADD CONSTRAINT fk_emergency_post_spec
  FOREIGN KEY (post_incident_spec_id) REFERENCES feature_specs(id);

CREATE TABLE spec_versions (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  spec_id             uuid NOT NULL REFERENCES feature_specs(id),
  project_id          uuid NOT NULL REFERENCES projects(id),
  version_number      int NOT NULL,
  status              text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','ANALYSIS','CLARIFICATION','INTERNAL_REVIEW','PENDING_CUSTOMER_APPROVAL','CHANGES_REQUESTED','APPROVED','REJECTED','SUPERSEDED')),
  based_on_version_id uuid NULL REFERENCES spec_versions(id),
  change_summary      text NULL,
  frozen_at           timestamptz NULL,
  content_hash        bytea NULL,
  canonical_content   jsonb NULL,
  created_by          uuid NOT NULL REFERENCES users(id),
  created_at          timestamptz NOT NULL DEFAULT now(),
  UNIQUE (spec_id, version_number),
  CHECK (frozen_at IS NULL OR (content_hash IS NOT NULL AND canonical_content IS NOT NULL)),
  CHECK (status NOT IN ('PENDING_CUSTOMER_APPROVAL','APPROVED') OR frozen_at IS NOT NULL)
);
CREATE UNIQUE INDEX ux_spec_versions_one_approved ON spec_versions (spec_id) WHERE status = 'APPROVED';
CREATE UNIQUE INDEX ux_spec_versions_one_open ON spec_versions (spec_id)
  WHERE status IN ('DRAFT','ANALYSIS','CLARIFICATION','INTERNAL_REVIEW','PENDING_CUSTOMER_APPROVAL');

ALTER TABLE feature_specs ADD CONSTRAINT fk_feature_specs_current FOREIGN KEY (current_version_id) REFERENCES spec_versions(id);
ALTER TABLE feature_specs ADD CONSTRAINT fk_feature_specs_approved FOREIGN KEY (approved_version_id) REFERENCES spec_versions(id);

CREATE OR REPLACE FUNCTION spec_versions_guard() RETURNS trigger AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.frozen_at IS NOT NULL THEN
      RAISE EXCEPTION 'frozen spec version % cannot be deleted', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN OLD;
  END IF;
  IF OLD.frozen_at IS NOT NULL THEN
    IF NEW.canonical_content IS DISTINCT FROM OLD.canonical_content
       OR NEW.content_hash IS DISTINCT FROM OLD.content_hash
       OR NEW.frozen_at IS DISTINCT FROM OLD.frozen_at
       OR NEW.version_number IS DISTINCT FROM OLD.version_number
       OR NEW.spec_id IS DISTINCT FROM OLD.spec_id THEN
      RAISE EXCEPTION 'spec version % is frozen', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status = 'APPROVED' AND NEW.status NOT IN ('APPROVED','SUPERSEDED') THEN
      RAISE EXCEPTION 'approved spec version % is immutable', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status IN ('REJECTED','SUPERSEDED','CHANGES_REQUESTED') AND NEW.status <> OLD.status THEN
      RAISE EXCEPTION 'terminal spec version % cannot change status', OLD.id USING ERRCODE = 'check_violation';
    END IF;
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_spec_versions_guard BEFORE UPDATE OR DELETE ON spec_versions
  FOR EACH ROW EXECUTE FUNCTION spec_versions_guard();

CREATE TABLE specification_sections (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  spec_version_id uuid NOT NULL REFERENCES spec_versions(id),
  section_key     text NOT NULL,
  position        int NOT NULL,
  title           text NOT NULL,
  content         text NOT NULL DEFAULT '',
  source_refs     jsonb NOT NULL DEFAULT '[]'::jsonb,
  ai_generated    boolean NOT NULL DEFAULT false,
  updated_by      uuid NULL REFERENCES users(id),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (spec_version_id, section_key)
);

CREATE OR REPLACE FUNCTION spec_sections_guard() RETURNS trigger AS $$
DECLARE
  v_id uuid;
  v_frozen timestamptz;
BEGIN
  v_id := COALESCE(NEW.spec_version_id, OLD.spec_version_id);
  SELECT frozen_at INTO v_frozen FROM spec_versions WHERE id = v_id;
  IF v_frozen IS NOT NULL THEN
    RAISE EXCEPTION 'sections of frozen spec version % are immutable', v_id USING ERRCODE = 'check_violation';
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_spec_sections_guard BEFORE INSERT OR UPDATE OR DELETE ON specification_sections
  FOR EACH ROW EXECUTE FUNCTION spec_sections_guard();

CREATE TABLE clarification_requests (
  id                      uuid PRIMARY KEY DEFAULT uuidv7(),
  spec_version_id         uuid NOT NULL REFERENCES spec_versions(id),
  question                text NOT NULL,
  status                  text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','ANSWERED','CANCELLED')),
  asked_by                uuid NOT NULL REFERENCES users(id),
  addressed_to_contact_id uuid NULL REFERENCES customer_contacts(id),
  created_at              timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE clarification_answers (
  id                       uuid PRIMARY KEY DEFAULT uuidv7(),
  clarification_request_id uuid NOT NULL REFERENCES clarification_requests(id),
  answer                   text NOT NULL,
  answered_by_user_id      uuid NULL REFERENCES users(id),
  answered_by_contact_id   uuid NULL REFERENCES customer_contacts(id),
  channel                  text NOT NULL DEFAULT 'WEB',
  answered_at              timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER trg_clarification_answers_append_only BEFORE UPDATE OR DELETE ON clarification_answers
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE spec_reviews (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  spec_version_id uuid NOT NULL REFERENCES spec_versions(id),
  reviewer_id     uuid NOT NULL REFERENCES users(id),
  decision        text NOT NULL CHECK (decision IN ('APPROVED_INTERNALLY','CHANGES_NEEDED')),
  comments        text NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL DEFAULT now()
);
