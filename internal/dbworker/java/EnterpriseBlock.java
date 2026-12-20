import java.sql.SQLException;

// T-SQL and Db2 SQL PL have explicit BEGIN/END compound statements. Their
// client-side terminators (GO, --#SET TERMINATOR) are handled by the editor.
// Never enable block parsing for read-only queries, plans or JDBC batches.
final class EnterpriseBlock {
    private final boolean tsql;
    private boolean first = true, create, routine, anonymous, afterEnd, afterBegin;
    private boolean begun, merge;
    private int depth;

    EnterpriseBlock(boolean tsql) { this.tsql = tsql; }

    void word(String word) throws SQLException {
        if (first) {
            first = false;
            create = word.equals("CREATE") || tsql && word.equals("ALTER");
            anonymous = word.equals("BEGIN");
        } else if (create) {
            if (word.equals("OR") || word.equals(tsql ? "ALTER" : "REPLACE")) return;
            routine = word.equals("PROCEDURE") || word.equals("TRIGGER") || word.equals("FUNCTION")
                || tsql && word.equals("PROC");
            create = false;
        }
        if (tsql && word.equals("MERGE")) merge = true;
        if (!anonymous && !routine) return;
        if (anonymous && (word.equals("COMMIT") || word.equals("ROLLBACK")
                || afterBegin && (word.equals("TRAN") || word.equals("TRANSACTION") || word.equals("DISTRIBUTED"))))
            throw new SQLException("请使用面板事务按钮管理事务");
        afterBegin = false;
        if (afterEnd) {
            afterEnd = false;
            if (!tsql && (word.equals("IF") || word.equals("FOR") || word.equals("WHILE")
                    || word.equals("LOOP") || word.equals("REPEAT"))) {
                // An SQL PL END IF / END LOOP is not the closing END of BEGIN.
                depth++;
                return;
            }
            if (!tsql && word.equals("CASE")) return;
        }
        if (word.equals("BEGIN")) {
            depth++;
            begun = afterBegin = true;
        } else if (depth>0 && word.equals("CASE")) depth++;
        else if (depth>0 && word.equals("END")) {
            depth--;
            afterEnd = true;
        }
    }

    boolean internal() {
        afterEnd = afterBegin = false;
        return depth>0;
    }

    boolean complete() { return begun && depth==0; }

    String finish(String sql) throws SQLException {
        if (depth!=0) throw new SQLException("SQL 代码块缺少匹配的 END");
        // MERGE requires its own terminal semicolon in T-SQL. Put it on
        // a new line in case the editor left a line comment at the end.
        return merge && !sql.endsWith(";") ? sql+"\n;" : sql;
    }
}
