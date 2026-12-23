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
        else if (meta.db.engine.equals("opengauss") && meta.db.compatibility.equals("B")) openGaussB();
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

    private void openGaussB() throws SQLException {
        // getImportedKeys fails in Dolphin mode and can abort the current
        // transaction. Read the native constraint arrays directly, using the
        // same subscript for each local/referenced column pair.
        meta.select("""
            SELECT k.conname,n.nspname,p.relname,k.confupdtype,k.confdeltype,k.pos,src.attname,ref.attname
              FROM (
                    SELECT c.conname,c.conrelid,c.confrelid,c.conkey,c.confkey,c.confupdtype,c.confdeltype,
                           pg_catalog.generate_subscripts(c.conkey,1) AS pos
                      FROM pg_catalog.pg_constraint c
                      JOIN pg_catalog.pg_class t ON t.oid=c.conrelid
                      JOIN pg_catalog.pg_namespace s ON s.oid=t.relnamespace
                     WHERE c.contype='f' AND s.nspname=COALESCE(NULLIF(?,''),current_schema()) AND t.relname=?
                   ) k
              JOIN pg_catalog.pg_class p ON p.oid=k.confrelid
              JOIN pg_catalog.pg_namespace n ON n.oid=p.relnamespace
              JOIN pg_catalog.pg_attribute src ON src.attrelid=k.conrelid AND src.attnum=k.conkey[k.pos]
              JOIN pg_catalog.pg_attribute ref ON ref.attrelid=k.confrelid AND ref.attnum=k.confkey[k.pos]
             ORDER BY k.conname,k.pos
            """,rs -> {
            Target target = new Target(rs.getString(1),meta.db.catalog,rs.getString(2),rs.getString(3),
                gaussRule(rs.getString(4)),gaussRule(rs.getString(5)));
            add(new Group(target,0),rs.getInt(6),rs.getString(7),rs.getString(8));
            return true;
        },meta.schema,meta.req.table);
    }

    private static String gaussRule(String code) {
        return switch (code) {
            case "a" -> "NO ACTION";
            case "r" -> "RESTRICT";
            case "c" -> "CASCADE";
            case "n" -> "SET NULL";
            case "d" -> "SET DEFAULT";
            default -> "";
        };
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
                // These JDBC keys are read only in the active internal
                // catalog. A reference to another database keeps that parent.
                if (meta.db.hasCatalogParent()) schema = meta.schema;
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
