// How the Adding page names what the API sends as values.

import { stamp } from './types-library';

/** short is a date and time as the panel writes them: "Oct 30 15:04". */
export function short(iso?: string): string {
  return iso ? stamp(iso) : '';
}

/** clock is a time of day: "15:04". */
export function clock(iso?: string): string {
  if (!iso) return '';
  return new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
}
