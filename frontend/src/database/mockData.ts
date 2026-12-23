import type { Column } from './api'
import type { DatabaseMockColumn } from '../studio'
import { generated, paramType } from './gridEdit'

export const rules = {
  skip: '跳过 / 数据库默认值', sequence: '递增序列', text: '前缀 + 序号', integer: '随机整数', decimal: '随机小数',
  boolean: '布尔值', date: '日期', time: '时间', datetime: '日期时间', uuid: 'UUID', name: '姓名',
  phone: '手机号', email: '邮箱', constant: '固定值', null: 'SQL NULL',
}
type Kind = keyof typeof rules
export type FieldRule = { column: Column, locked: boolean, required: boolean, kind: Kind, value: string }
export const prompts: Partial<Record<Kind, string>> = {
  sequence: '起始值，默认 1', text: '文本前缀，可留空', integer: '下限,上限，例如 0,100',
  decimal: '整数边界，例如 0,100', constant: '固定值，留空为空字符串',
}

function infer(engine: string, col: Column): Kind {
  if (col.type?.trim().toUpperCase() === 'UUID') return 'uuid'
  const type = paramType(col, engine)
  if (/^(UUID|UNIQUEIDENTIFIER)$/.test(type)) return 'uuid'
  if (/^(BOOL|BOOLEAN|BIT)$/.test(type) || col.jdbcType === 16) return 'boolean'
  if (/^(DATETIME|TIMESTAMP|SMALLDATETIME)/.test(type) || [93,2014].includes(col.jdbcType)) return 'datetime'
  if (/^TIME/.test(type) || [92,2013].includes(col.jdbcType)) return 'time'
  if (type === 'DATE' || col.jdbcType === 91) return 'date'
  if (/^(BIG|SMALL|TINY|MEDIUM|U)?INT|^SERIAL/.test(type) || [-6,5,4,-5].includes(col.jdbcType))
    return col.primaryKey ? 'sequence' : 'integer'
  if (/^(FLOAT|DECIMAL|NUMERIC|NUMBER|REAL|DOUBLE|MONEY)/.test(type) || [2,3,6,7,8].includes(col.jdbcType))
    return col.primaryKey ? 'sequence' : 'decimal'
  if (type === 'BINARY' || /JSON|XML|ARRAY|GEOMETRY/.test(type)) return col.nullable || col.default ? 'skip' : 'constant'
  if (/email|e_mail|邮箱/i.test(col.name)) return 'email'
  if (/phone|mobile|手机/i.test(col.name)) return 'phone'
  if (!col.primaryKey && /^(real_?name|full_?name|姓名)$/i.test(col.name)) return 'name'
  return 'text'
}
export function makeRule(engine: string, column: Column): FieldRule {
  const locked = !!column.autoIncrement || generated(engine, column)
  const required = !locked && !column.nullable && !column.default
  const kind = locked || column.default ? 'skip' : infer(engine, column)
  return { column, locked, required, kind, value: kind === 'text' && (!column.size || column.size >= 14) ? 'mock_' : '' }
}
export function mockColumns(fields: FieldRule[]): DatabaseMockColumn[] {
  return fields.filter(f => !f.locked && f.kind !== 'skip').map(f => ({
    name: f.column.name, kind: f.kind, value: prompts[f.kind] ? f.value : '',
  }))
}
export function mockIssue(rows: number, batch: number, fields: FieldRule[]) {
  if (!Number.isInteger(rows) || rows < 1 || rows > 10_000_000) return '请输入 1 到 1000 万之间的整数行数'
  if (!Number.isInteger(batch) || batch < 1 || batch > 500) return '每批行数应为 1 到 500 的整数'
  if (!fields.some(f => !f.locked && f.kind !== 'skip')) return '请至少为一个可写字段设置生成规则'
  for (const {column, required, locked, kind, value} of fields) {
    if (locked) continue
    if ((kind === 'skip' && required) || (kind === 'null' && !column.nullable)) return column.name + ' 需要填写有效值'
    if (kind === 'sequence' && value && !/^[+-]?\d+$/.test(value.trim())) return column.name + ' 的起始值应为整数'
    if ((kind === 'integer' || kind === 'decimal') && value && !/^[+-]?\d+\s*,\s*[+-]?\d+$/.test(value.trim())) return column.name + ' 的范围需填写两个整数，以英文逗号分隔'
  }
  return ''
}
