// quoteIdent quotes a table name for a generated statement: unquoted, names
// such as `order` or `my-table` are syntax errors (F73202).
export function quoteIdent(name: string): string {
  return '`' + name.replaceAll('`', '``') + '`';
}
