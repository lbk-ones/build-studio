import java.sql.*;

// A JDBC fetch size is only a hint. Limit the actual server query, release
// the statement after every page and retain just the continuation offset.
final class TableBrowse implements PageSource {
    static final String UNSTABLE = "没有唯一排序时，翻页可能重复或遗漏行，建议按唯一字段排序";
    private final DbSession db;
    private final String sql;
    private final boolean ordered;
    private long consumed;

    TableBrowse(DbSession db, Request req, SqlText.Parsed parsed) throws SQLException {
        checkSource(db,req,parsed);
        this.db = db;
        sql = parsed.sql();
        ordered = parsed.ordered();
    }

    static boolean checkSource(DbSession db, Request req, SqlText.Parsed parsed) throws SQLException {
        String base = "SELECT * FROM " + db.qualified(req);
        String sql = parsed.sql();
        if (req.params.length != 0 || req.batch.length != 0 || !parsed.verb().equals("SELECT") ||
                !(sql.equals(base) || sql.startsWith(base+"\nWHERE ") || sql.startsWith(base+"\nORDER BY ")))
            throw new SQLException("分页浏览仅支持对象浏览器生成的单表查询");
        return sql.equals(base);
    }

    static String pageSQL(String engine, String sql, boolean ordered, long offset, int count) {
        return switch (engine) {
            case "generic","sqlserver","db2","oracle" -> sql +
                (engine.equals("sqlserver") && !ordered ? "\nORDER BY (SELECT NULL)" : "") +
                "\nOFFSET "+offset+" ROWS FETCH NEXT "+count+" ROWS ONLY";
            case "gbase" -> "SELECT SKIP "+offset+" FIRST "+count+sql.substring(6);
            case "hive","doris","starrocks" -> sql+"\nLIMIT "+offset+", "+count;
            // IRIS exposes the position in a derived table as %VID.
            case "iris" -> "SELECT TOP "+count+" * FROM (SELECT TOP "+(offset+count)+sql.substring(6)+
                "\n) AS src WHERE src.%VID > "+offset+" ORDER BY src.%VID";
            default -> sql+"\nLIMIT "+count+" OFFSET "+offset;
        };
    }

    @Override public Reply page(Operation op, int limit) throws Exception {
        String query = pageSQL(db.engine,sql,ordered,consumed,limit+1);
        try (Statement stmt = db.conn.createStatement()) {
            op.watch(stmt);
            try { stmt.setFetchSize(Math.min(50,limit)); }
            catch (SQLException | UnsupportedOperationException ignored) {}
            op.check();
            try (ResultSet rows = stmt.executeQuery(query)) {
                Reply page = new Cursor(stmt,rows,db.sqlite).page(op,limit);
                // The wire byte budget can stop a page before the SQL limit.
                consumed += page.rows.size();
                if (page.more && !ordered) page.message = UNSTABLE;
                return page;
            }
        }
    }

    @Override public void close() {}
}
