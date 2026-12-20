import java.sql.*;
import java.util.*;

// A pgJDBC auto-commit SELECT buffers the entire response before the first
// ResultSet.next(). For the generated table view only, keep a continuation
// key between pages instead of holding a snapshot while the user is idle.
final class PostgresBrowse implements PageSource {
    private final DbSession db;
    private final String schema, table, sql;
    private final boolean ordered;
    private boolean seek;
    private List<Key> keys;
    private String order;
    private String[] anchor;
    private long consumed;

    PostgresBrowse(DbSession db, Request req, SqlText.Parsed parsed) throws SQLException {
        if (!db.engine.equals("postgresql") || db.transaction)
            throw new SQLException("分页浏览仅适用于 PostgreSQL 自动提交会话");
        Postgres.checkCatalog(db,req.catalog);
        // A change of search_path (or a shadowing temporary table) must
        // never redirect the next page to a different relation.
        if (req.schema.isEmpty()) throw new SQLException("分页浏览必须选择目标模式","3F000");
        this.db = db;
        schema = req.schema;
        table = req.table;
        sql = parsed.sql();
        ordered = parsed.ordered();
        String base = "SELECT * FROM " + db.qualified(req);
        seek = sql.equals(base);
        String suffix = sql.startsWith(base) ? sql.substring(base.length()).stripLeading() : "";
        if (req.params.length != 0 || req.batch.length != 0 || !parsed.verb().equals("SELECT") ||
                !(seek || suffix.startsWith("WHERE ") || suffix.startsWith("ORDER BY ")))
            throw new SQLException("分页浏览仅支持对象浏览器生成的单表查询");
    }

    // Plain inheritance does not enforce the parent's PK across children.
    // A partitioned table with its own PK does. Preserve key order even when
    // physical columns, names, and the index are in three different orders.
    private static final String KEYS = """
        SELECT c.oid, k.oid, a.attname, a.atttypid
          FROM pg_catalog.pg_class c
          JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
          JOIN pg_catalog.pg_constraint k ON k.conrelid=c.oid AND k.contype='p'
          CROSS JOIN LATERAL pg_catalog.unnest(k.conkey) WITH ORDINALITY AS keycol(num,pos)
          JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum=keycol.num
         WHERE n.nspname=? AND c.relname=?
           AND (c.relkind='p' OR (c.relkind='r' AND NOT EXISTS
                (SELECT 1 FROM pg_catalog.pg_inherits i WHERE i.inhparent=c.oid)))
         ORDER BY keycol.pos
        """;
    private record Key(long relation, long constraint, String name, long type) {}

    private void checkKey(Operation op) throws SQLException {
        List<Key> current = new ArrayList<>();
        try (PreparedStatement stmt = db.conn.prepareStatement(KEYS)) {
            op.watch(stmt);
            stmt.setString(1,schema);
            stmt.setString(2,table);
            try (ResultSet rows = stmt.executeQuery()) {
                while (rows.next())
                    current.add(new Key(rows.getLong(1),rows.getLong(2),rows.getString(3),rows.getLong(4)));
            }
        }
        if (keys != null && !keys.equals(current)) throw new SQLException("表或主键已变更，请刷新后重新浏览");
        if (keys != null) return;
        keys = current;
        StringJoiner columns = new StringJoiner(", ");
        for (Key k : keys) columns.add(db.quote(k.name));
        order = columns.toString();
    }

    @Override public Reply page(Operation op, int limit) throws Exception {
        db.beginPrivateRead(op);
        try {
            checkKey(op);
            String query = sql;
            if (anchor != null) query += "\nWHERE (" + order + ") > (" + "?,".repeat(keys.size()-1) + "?)";
            if (!keys.isEmpty()) query += (ordered ? "\n, " : "\nORDER BY ") + order;
            query += "\nLIMIT " + (limit+1);
            if (!seek && consumed != 0) query += " OFFSET " + consumed;
            Reply page = read(op,limit,query);
            if (page.more && keys.isEmpty()) {
                page.more = false;
                page.message = "没有可确定行顺序的主键，仅预览第一页。要继续浏览，请开启事务后刷新表数据";
            } else if (page.more) {
                if (seek) rememberKey(page);
                consumed += page.rows.size();
                page.message = (seek ? "按主键续读" : "按排序和主键分页") + "，翻页时可见其他事务已提交的变化";
            }
            return page;
        } finally {
            db.endPrivateRead();
        }
    }

    private Reply read(Operation op, int limit, String query) throws Exception {
        // A plain Statement preserves native JSON ? operators in WHERE.
        // Parameter markers are used only on our own unfiltered keyset SQL.
        try (Statement stmt = anchor == null ? db.conn.createStatement() : db.conn.prepareStatement(query)) {
            op.watch(stmt);
            stmt.setFetchSize(Math.min(Postgres.FETCH_ROWS,limit));
            if (anchor != null) {
                PreparedStatement bound = (PreparedStatement)stmt;
                for (int i=0; i<anchor.length; i++) bound.setObject(i+1,anchor[i],Types.OTHER);
            }
            op.check();
            try (ResultSet rows = anchor == null ? stmt.executeQuery(query) : ((PreparedStatement)stmt).executeQuery()) {
                return new Cursor(stmt,rows,false).page(op,limit);
            }
        }
    }

    private void rememberKey(Reply page) throws SQLException {
        // Use the last row actually returned. The wire byte/cell budget can
        // stop a page before its requested limit and before a pending row.
        String[] last = page.rows.get(page.rows.size()-1);
        Map<String,Integer> positions = new HashMap<>();
        for (int i=0; i<page.columns.size(); i++) positions.put(page.columns.get(i).name,i);
        anchor = new String[keys.size()];
        for (int i=0; i<keys.size(); i++) {
            Integer pos = positions.get(keys.get(i).name);
            if (pos == null || last[pos] == null) throw new SQLException("主键不可用，请刷新后重新浏览");
            Column key = page.columns.get(pos);
            boolean exact = switch (key.jdbcType) {
                case Types.SMALLINT, Types.INTEGER, Types.BIGINT, Types.NUMERIC, Types.DECIMAL,
                     Types.CHAR, Types.VARCHAR, Types.BOOLEAN, Types.BIT -> true;
                default -> "uuid".equalsIgnoreCase(key.type);
            };
            // Binary/display conversions and abbreviated keys aren't safe
            // to bind. The fallback retains the same unique ORDER BY.
            if (!exact || page.truncated && last[pos].endsWith(Cursor.CUT)) {
                seek = false;
                anchor = null;
                return;
            }
            anchor[i] = last[pos];
        }
    }

    // No JDBC resources survive page(). Dropping the continuation is enough.
    @Override public void close() {}
}
