// The e2e suite seeds and deletes fixtures. Prisma loads sentinel-api/.env on
// import (and `bun run` injects it too), so a host run without an explicit
// DATABASE_URL would silently target the development database. This guard runs
// as Jest globalSetup and refuses any database whose name is not a test one.

const TEST_DATABASE_NAME = /(^|_)tests?(_|$)/;

export function assertDisposableTestDatabase(url: string | undefined): void {
  if (!url) {
    throw new Error(
      'Refusing to run e2e tests: DATABASE_URL is not set. Point it at a disposable test database (e.g. sentinel_tests_db).',
    );
  }

  let databaseName: string;
  try {
    databaseName = decodeURIComponent(new URL(url).pathname.replace(/^\//, ''));
  } catch {
    throw new Error('Refusing to run e2e tests: DATABASE_URL is not a valid URL.');
  }

  if (!TEST_DATABASE_NAME.test(databaseName)) {
    throw new Error(
      `Refusing to run e2e tests against database "${databaseName}": DATABASE_URL must point at a disposable test database whose name contains "test" (e.g. sentinel_tests_db). Prisma loads sentinel-api/.env, so set DATABASE_URL explicitly.`,
    );
  }
}

export default function globalSetup(): void {
  assertDisposableTestDatabase(process.env.DATABASE_URL);
}
