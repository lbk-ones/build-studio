import java.lang.reflect.Proxy;
import java.sql.*;
import javax.sql.rowset.RowSetMetaDataImpl;

// No server or driver JAR required. Once the simulated FE stream ends,
// next() must never be called again, even with buffered pages left to read.
final class DorisStreamChecks {
    private static void check(int total, int width, boolean large) throws Exception {
        RowSetMetaDataImpl meta = new RowSetMetaDataImpl();
        meta.setColumnCount(1);
        meta.setColumnName(1,"id");
        meta.setColumnLabel(1,"id");
        meta.setColumnType(1,Types.VARCHAR);
        meta.setColumnTypeName(1,"VARCHAR");
        int[] pos = {0};
        String padding = "x".repeat(width);
        ResultSet rows = (ResultSet) Proxy.newProxyInstance(DorisStreamChecks.class.getClassLoader(),
            new Class<?>[]{ResultSet.class}, (proxy,m,args) -> switch (m.getName()) {
                case "getMetaData" -> meta;
                case "getString" -> pos[0] + padding;
                case "next" -> {
                    if (pos[0] > total) throw new AssertionError("read past EOF");
                    yield ++pos[0] <= total;
                }
                default -> throw new AssertionError(m.getName());
            });
        Cursor cursor = new Cursor(null,rows,false,true);
        int count = 0;
        Reply page;
        do {
            int limit = count == 0 ? 50 : 113;
            page = cursor.page(new Operation(1),limit);
            if (count == 0 && (page.streaming != large || pos[0] > 4097))
                throw new AssertionError("incorrect stream reservation");
            if (page.rows.size() > limit || (page.more && page.rows.isEmpty()))
                throw new AssertionError("incorrect page size");
            for (String[] row : page.rows)
                if (!row[0].equals(++count + padding)) throw new AssertionError("lost or duplicated row");
        } while (page.more);
        if (count != total || page.streaming) throw new AssertionError("incorrect end of stream");
    }

    public static void main(String[] args) throws Exception {
        check(0,0,false);
        check(50,0,false);
        check(121,0,false);
        check(5001,0,true);
        check(131,40000,true); // byte limit reached while filling the bounded queue
        check(102,65536 - 8,true); // byte limit reached before the first 50 rows
        for (SQLException error : new SQLException[]{
                new SQLException("Index 1 out of bounds for length 1","S1000"),
                new SQLException("Index 3158882 out of bounds for length 3158538","S1000"),
                new SQLException("driver error","S1000",new OutOfMemoryError()),
                new SQLException("cancelled","70100"), new SQLTimeoutException()})
            if (!AgentJdbc.unsafeDorisResponse(error)) throw new AssertionError("reused broken socket");
        if (AgentJdbc.unsafeDorisResponse(new SQLException("SQL syntax error","42000")) ||
                AgentJdbc.unsafeDorisResponse(new SQLException("ordinary driver error","S1000")))
            throw new AssertionError("discarded healthy socket");
    }
}
