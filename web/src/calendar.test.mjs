import test from 'node:test'
import assert from 'node:assert/strict'
import {firstDay,lastDay,monthGrid,moveDay,moveMonth} from './calendar.ts'

test('calendar uses Monday columns, a fixed height and complete adjacent weeks',()=>{
  const feb=monthGrid('2024-02-29')
  assert.equal(feb.length,42)
  assert.equal(feb[0],'2024-01-29')
  assert.equal(feb[31],'2024-02-29')
  assert.equal(feb.at(-1),'2024-03-10')
  assert.equal(monthGrid('2024-01-08')[0],'2024-01-01')
  assert.equal(monthGrid('2026-12-29')[29],'2026-12-29')
})

test('month and keyboard movement clamp day of month, not elapsed hours',()=>{
  assert.equal(moveMonth('2024-01-31',1),'2024-02-29')
  assert.equal(moveDay('2024-02-29','PageDown',true),'2025-02-28')
  assert.equal(moveDay('2026-03-08','ArrowRight'),'2026-03-09')
  assert.equal(moveDay('2026-03-08','Home'),'2026-03-02')
  assert.equal(moveDay('2026-03-02','End'),'2026-03-08')
  assert.equal(moveDay('2026-01-01','ArrowUp'),'2025-12-25')
  assert.equal(moveDay('2026-01-01','Enter'),undefined)
})

test('no day can escape the history filter range',()=>{
  assert.equal(moveDay(firstDay,'ArrowLeft'),firstDay)
  assert.equal(moveMonth(lastDay,1),lastDay)
  assert.equal(moveDay(lastDay,'End'),lastDay)
  assert.deepEqual(monthGrid(firstDay).slice(0,4),['','','',firstDay])
  assert.equal(monthGrid(lastDay).at(-1),'')
})
