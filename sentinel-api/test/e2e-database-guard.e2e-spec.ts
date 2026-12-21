import { assertDisposableTestDatabase } from './e2e-database-guard';

describe('assertDisposableTestDatabase', () => {
  it.each([
    'postgresql://postgres:postgres@127.0.0.1:5432/sentinel_tests_db',
    'postgresql://postgres:postgres@localhost:5432/sentinel_test',
    'postgres://user:pw@db:5432/test_db?schema=public',
  ])('accepts a dedicated test database: %s', (url) => {
    expect(() => assertDisposableTestDatabase(url)).not.toThrow();
  });

  it('refuses the development database and names it without leaking credentials', () => {
    const url = 'postgresql://postgres:s3cret-pass@localhost:5432/sentinel_db';
    expect(() => assertDisposableTestDatabase(url)).toThrow(
      'Refusing to run e2e tests against database "sentinel_db": DATABASE_URL must point at a disposable test database whose name contains "test" (e.g. sentinel_tests_db). Prisma loads sentinel-api/.env, so set DATABASE_URL explicitly.',
    );
    expect(() => assertDisposableTestDatabase(url)).not.toThrow(/s3cret-pass/);
  });

  it('refuses a name that only contains "test" inside another word', () => {
    expect(() =>
      assertDisposableTestDatabase('postgresql://u:p@localhost:5432/latest_prod'),
    ).toThrow('Refusing to run e2e tests against database "latest_prod"');
  });

  it.each([undefined, ''])('refuses a missing DATABASE_URL (%p)', (url) => {
    expect(() => assertDisposableTestDatabase(url)).toThrow(
      'Refusing to run e2e tests: DATABASE_URL is not set. Point it at a disposable test database (e.g. sentinel_tests_db).',
    );
  });

  it('refuses an unparsable DATABASE_URL', () => {
    expect(() => assertDisposableTestDatabase('not a url')).toThrow(
      'Refusing to run e2e tests: DATABASE_URL is not a valid URL.',
    );
  });
});
