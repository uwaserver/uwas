import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { HealthStatus } from './HealthStatus';

// #169: one vocabulary (Up / Error / Down) on the Dashboard and Domains pages.
describe('HealthStatus', () => {
  it('names the three probe results', () => {
    render(
      <>
        <HealthStatus health={{ status: 'up', code: 200, ms: 12 }} />
        <HealthStatus health={{ status: 'error', code: 502, ms: 30, error: '' }} />
        <HealthStatus health={{ status: 'down', code: 0, ms: 0, error: 'dial tcp: refused' }} />
      </>,
    );
    expect(screen.getByText('Up')).toBeTruthy();
    expect(screen.getByText('Error 502')).toBeTruthy();
    expect(screen.getByText('Down').closest('[title]')?.getAttribute('title')).toBe('Down: dial tcp: refused');
  });
});
