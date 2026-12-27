import { describe, expect, it } from 'vitest'
import { initials, shortId } from '../app/lib/people'

describe('people', () => {
  it('initials', () => {
    expect(initials('Olive')).toBe('O')
    expect(initials('  bob van  dyke ')).toBe('BD')
    expect(initials('🦊 fox')).toBe('🦊F')
    expect(initials(' ')).toBe('?')
  })
  it('shortId', () => {
    expect(shortId('abcdefghijklmnopqrstuvwxyz')).toBe('abcdef…wxyz')
    expect(shortId('short')).toBe('short')
  })
})
