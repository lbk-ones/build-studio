import java.sql.*;
import java.util.*;
import static java.sql.DatabaseMetaData.*;

// JDBC can interleave composite keys referencing the same parent, since its
// documented sort order puts KEY_SEQ ahead of the name. Keep both columns in
// one pair until after sorting; never infer the order from either table.
final class ForeignKeys {
    private record Target(String name, String catalog, String schema, String table, String onUpdate,
                          String onDelete) {}
    private record Group(Target target, int id) {}

    private final Metadata meta;
    private final Map<Group,List<ForeignColumn>> groups = new LinkedHashMap<>();
    private final Map<Group,Integer> occurrences = new HashMap<>();
    private int budget;

    ForeignKeys(Metadata meta, int budget) {
        this.meta = meta;
        this.budget = budget;
    }

    List<DbForeignKey> load() throws SQLException {
        if (meta.db.sqlite) sqlite();
        else jdbc();
        List<DbForeignKey> result = new ArrayList<>();
        for (var entry : groups.entrySet()) {
            Target target = entry.getKey().target;
            List<ForeignColumn> columns = entry.getValue();
            columns.sort(Comparator.comparingInt(ForeignColumn::position));
            for (int i=0; i<columns.size(); i++) {
                if (columns.get(i).position() != i+1) throw new SQLException("外键列序号不完整");
            }
            result.add(new DbForeignKey(target.name,target.catalog,target.schema,target.table,
                target.onUpdate,target.onDelete,columns));
        }
        return result;
    }

    private void jdbc() throws SQLException {
        String owner = meta.db.mysql || meta.schema.isEmpty() ? null : meta.schema;
        DatabaseMetaData md = meta.db.conn.getMetaData();
        try (ResultSet rs = md.getImportedKeys(meta.jdbcCatalog(),owner,meta.req.table)) {
            if (rs == null) throw new SQLFeatureNotSupportedException();
            meta.eachRow(rs,row -> {
                String name = Objects.toString(row.getString("FK_NAME"),"");
                String catalog = row.getString("PKTABLE_CAT"), schema = row.getString("PKTABLE_SCHEM");
                if (meta.db.mysql && (catalog == null || catalog.isEmpty()) && schema != null) {
                    catalog = schema;
                    schema = "";
                }
                Target target = new Target(name,catalog == null ? meta.catalog : catalog,schema,
                    row.getString("PKTABLE_NAME"),rule(row,"UPDATE_RULE"),rule(row,"DELETE_RULE"));
                int position = row.getInt("KEY_SEQ");
                // Some drivers omit FK_NAME. Separate repeated ordinals rather
                // than merging all anonymous constraints onto the same table.
                int id = name.isEmpty() ? occurrences.merge(new Group(target,position),1,Integer::sum) : 0;
                add(new Group(target,id),position,row.getString("FKCOLUMN_NAME"),row.getString("PKCOLUMN_NAME"));
                return true;
            });
        }
    }

    private static String rule(ResultSet row, String label) throws SQLException {
        int code = row.getInt(label);
        if (row.wasNull()) return "";
        return switch (code) {
            case importedKeyCascade -> "CASCADE";
            case importedKeyRestrict -> "RESTRICT";
            case importedKeySetNull -> "SET NULL";
            case importedKeySetDefault -> "SET DEFAULT";
            case importedKeyNoAction -> "NO ACTION";
            default -> "";
        };
    }

    private void sqlite() throws SQLException {
        // PRAGMA identifies constraints by id, including anonymous constraints.
        // REFERENCES parent without explicit column names means the parent's
        // primary key in key order, which can differ from the table order.
        meta.select("""
            SELECT fk.id, fk.seq+1, fk."table", fk."from",
                   COALESCE(fk."to", (SELECT c.name FROM pragma_table_info(fk."table", ?) c
                                       WHERE c.pk=fk.seq+1)),
                   fk.on_update, fk.on_delete
              FROM pragma_foreign_key_list(?, ?) fk
             ORDER BY fk.id, fk.seq
            """, rs -> {
            Target target = new Target("",meta.catalog,"",rs.getString(3),rs.getString(6),rs.getString(7));
            add(new Group(target,rs.getInt(1)),rs.getInt(2),rs.getString(4),rs.getString(5));
            return true;
        },meta.catalog,meta.req.table,meta.catalog);
    }

    private void add(Group group, int position, String local, String referenced) throws SQLException {
        Target target = group.target;
        if (position < 1 || position > Wire.MAX_COLUMNS || target.table == null || local == null)
            throw new SQLException("外键元数据不完整");
        List<ForeignColumn> columns = groups.computeIfAbsent(group,k -> new ArrayList<>());
        if (columns.isEmpty()) {
            budget -= 192 + Wire.jsonBytes(target.name) + Wire.jsonBytes(target.catalog)
                + Wire.jsonBytes(target.schema) + Wire.jsonBytes(target.table)
                + Wire.jsonBytes(target.onUpdate) + Wire.jsonBytes(target.onDelete);
        }
        budget -= 32 + Wire.jsonBytes(local) + Wire.jsonBytes(referenced);
        if (budget < 0 || groups.size() > Wire.MAX_COLUMNS || columns.size() >= Wire.MAX_COLUMNS)
            throw new SQLException("外键信息超出单页限制");
        columns.add(new ForeignColumn(position,local,referenced));
    }
}
