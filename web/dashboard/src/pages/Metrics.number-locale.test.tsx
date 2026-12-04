import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import Metrics from './Metrics';

// The key-metric cards formatted values with toLocaleString() and no locale,
// so in a browser whose locale groups with "." (de, tr, ...) 4472 showed as
// "4.472" while the table below printed the raw "4472" for the same metric.

const api = vi.hoisted(() => ({ fetchMetrics: vi.fn() }));
vi.mock('@/lib/api', () => api);

const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

describe('Metrics number formatting', () => {
  const original = Number.prototype.toLocaleString;

  beforeEach(() => {
    vi.clearAllMocks();
    // Behave like a browser set to German: no explicit locale -> de-DE.
    Number.prototype.toLocaleString = function (this: number, locales?: Intl.LocalesArgument, options?: Intl.NumberFormatOptions) {
      return new Intl.NumberFormat(locales ?? 'de-DE', options).format(this);
    };
    api.fetchMetrics.mockResolvedValue([
      '# HELP uwas_requests_total Total requests',
      'uwas_requests_total 4472',
      'uwas_bytes_total 1234567',
      'uwas_ratio_total 0.5',
    ].join('\n'));
  });

  afterEach(() => { Number.prototype.toLocaleString = original; });

  it('shows the same digits in the card as in the table, whatever the browser locale', async () => {
    render(<Metrics />); await flush();
    const cards = Array.from(document.querySelectorAll('p, div, span'))
      .map(e => e.textContent ?? '')
      .filter(t => /^[\d.,]+$/.test(t));
    console.log('EXPECTED: card shows 4,472 / 1,234,567 (en-US grouping, never "4.472")');
    console.log('ACTUAL: numeric texts=' + JSON.stringify([...new Set(cards)]));
    expect(screen.getByText('4,472')).toBeTruthy();
    expect(screen.getByText('1,234,567')).toBeTruthy();
    expect(screen.queryByText('4.472')).toBeNull();
    expect(screen.queryByText('1.234.567')).toBeNull();
  });

  it('control: the table keeps the raw value and non-finite values stay raw', async () => {
    api.fetchMetrics.mockResolvedValue('uwas_up_total +Inf\nuwas_requests_total 4472');
    render(<Metrics />); await flush();
    expect(screen.getAllByText('4472').length).toBeGreaterThan(0);
    expect(screen.getAllByText('+Inf').length).toBeGreaterThan(0);
  });
});
