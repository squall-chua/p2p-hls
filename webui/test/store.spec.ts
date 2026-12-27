import { describe, it, expect } from 'vitest'
import { refetchFor } from '../app/lib/store'

describe('refetchFor', () => {
  it('maps event types to the snapshots to refetch', () => {
    expect(refetchFor('presence')).toContain('presence')
    expect(refetchFor('library')).toEqual(['library'])
    expect(refetchFor('request')).toContain('requests')
    expect(refetchFor('parties')).toEqual(['parties'])
    expect(refetchFor('audience')).toContain('audience')
    expect(refetchFor('audience')).toContain('now-watching')
    expect(refetchFor('party-ended')).toContain('audience')
    expect(refetchFor('party-ended')).toContain('now-watching')
    expect(refetchFor('unknown')).toEqual([])
  })
})
