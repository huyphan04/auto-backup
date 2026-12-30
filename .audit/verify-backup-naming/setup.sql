DROP DATABASE IF EXISTS scorex_test;
DROP ROLE IF EXISTS verify;
CREATE ROLE verify LOGIN PASSWORD 'verify_pass';
CREATE DATABASE scorex_test OWNER verify;
\c scorex_test
CREATE TABLE backup_check(id serial PRIMARY KEY, note text);
INSERT INTO backup_check(note) VALUES ('hello-verify');
GRANT ALL ON ALL TABLES IN SCHEMA public TO verify;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO verify;