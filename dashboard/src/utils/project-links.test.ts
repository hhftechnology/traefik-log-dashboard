import { describe, expect, it } from 'vitest';
import { releaseNotesUrl, REPOSITORY_URL } from './project-links';

describe('releaseNotesUrl', () => {
  it.each(['v4.0.0', '4.0.0'])('links %s to its own notes', (version) => {
    expect(releaseNotesUrl(version)).toBe(`${REPOSITORY_URL}/releases/tag/v4.0.0`);
  });

  it.each(['dev', 'v4.0.0-dev.12', 'v4.0.0+abc', ''])('links the build %j, which has no notes, to the list', (version) => {
    expect(releaseNotesUrl(version)).toBe(`${REPOSITORY_URL}/releases`);
  });
});
