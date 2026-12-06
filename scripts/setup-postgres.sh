#!/usr/bin/env bash
# setup-postgres.sh — idempotent PostgreSQL setup for Phone Price BD.
# The VM wipes everything outside ~ on restart, so this script lives in the
# repo and is re-run after any restart. It installs PostgreSQL 16 (Ubuntu
# noble), creates the database + user, and applies migrations/001_schema.sql.
set -euo pipefail
cd "$(dirname "$0")/.."

if ! command -v psql >/dev/null 2>&1; then
  echo "Installing PostgreSQL..."
  sudo apt-get update -qq
  DEBIAN_FRONTEND=noninteractive sudo apt-get install -y -qq postgresql postgresql-contrib
fi

# Start the cluster (works with or without systemd)
if command -v pg_lsclusters >/dev/null 2>&1; then
  if ! pg_lsclusters | grep -q " online"; then
    sudo pg_ctlcluster "$(pg_lsclusters | awk 'NR==2{print $1}')" "$(pg_lsclusters | awk 'NR==2{print $2}')" start || true
  fi
fi
sudo service postgresql start || true

DB_PASS="${DB_PASSWORD:-phonepricebd}"
sudo -u postgres psql -tc "SELECT 1 FROM pg_roles WHERE rolname='phonepricebd'" | grep -q 1 || \
  sudo -u postgres psql -c "CREATE USER phonepricebd WITH PASSWORD '$DB_PASS'"
sudo -u postgres psql -tc "SELECT 1 FROM pg_database WHERE datname='phonepricebd'" | grep -q 1 || \
  sudo -u postgres psql -c "CREATE DATABASE phonepricebd OWNER phonepricebd"

export PGPASSWORD="$DB_PASS"
psql -h localhost -U phonepricebd -d phonepricebd -v ON_ERROR_STOP=1 -f migrations/001_schema.sql
psql -h localhost -U phonepricebd -d phonepricebd -v ON_ERROR_STOP=1 -f migrations/002_images.sql
psql -h localhost -U phonepricebd -d phonepricebd -v ON_ERROR_STOP=1 -f migrations/003_categories.sql
echo "PostgreSQL ready: phonepricebd@localhost:5432/phonepricebd"
