import java.sql.SQLException;

// SQL qualification is a projection of the selected path. In particular,
// the current database need not appear in an SQL identifier. Namespace and
// quote come from the local driver manifest shared with the SQL editor.
record IdentifierDialect(String namespace, char open, boolean hive) {
    boolean catalogOnly() { return namespace.equals("catalog"); }

    String quote(String identifier) throws SQLException {
        if (identifier == null || identifier.isEmpty() || identifier.indexOf(0) >= 0 || identifier.length() > 1024)
            throw new SQLException("对象名称无效");
        if (hive && identifier.contains("${"))
            throw new SQLException("Hive 对象名称不能含变量替换表达式");
        String end = open == '[' ? "]" : String.valueOf(open);
        return open + identifier.replace(end, end+end) + end;
    }

    String qualified(String catalog, String schema, String table) throws SQLException {
        String name = quote(table);
        if (catalogOnly()) return catalog == null || catalog.isEmpty() ? name : quote(catalog) + "." + name;
        boolean hasSchema = schema != null && !schema.isEmpty();
        if (hasSchema) name = quote(schema) + "." + name;
        if (namespace.equals("both") && catalog != null && !catalog.isEmpty())
            name = quote(catalog) + (hasSchema ? "." : "..") + name;
        return name;
    }
}
