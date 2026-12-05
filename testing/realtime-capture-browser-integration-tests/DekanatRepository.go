package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	_ "github.com/nakagami/firebirdsql"
)

// The connection from CI (through the VPN) to the Dekanat DB is sometimes reset
// ("read: connection reset by peer"), so the work with the DB is retried
// on a new connection.
var (
	dbAttempts       = 5
	dbRetryDelay     = 3 * time.Second // multiplied by the attempt number
	dbAttemptTimeout = 60 * time.Second
)

type DekanatRepository struct {
	db     *sql.DB
	dsn    string
	secret string
}

type TeacherWithActiveLesson struct {
	IsCustomGroup  bool
	LessonId       uint
	LessonDate     time.Time
	DisciplineId   uint
	GrpId          uint
	GroupName      string
	DisciplineName string
	Semester       uint
	TeacherId      uint
	Ln             string
	Fn             string
	Pn             string
	Login          string
	Password       string
}

// maskedForLog returns a copy that is safe to print: the CI logs of this repo are public.
func (record TeacherWithActiveLesson) maskedForLog() TeacherWithActiveLesson {
	record.Login = "***"
	record.Password = "***"
	return record
}

func NewDekanatRepository(dsn string, secret string) (*DekanatRepository, error) {
	r := &DekanatRepository{
		dsn:    dsn,
		secret: secret,
	}

	err := r.withRetry("connect to Dekanat DB", func(ctx context.Context) error {
		return nil // withRetry connects and pings before it calls this
	})
	if err != nil {
		return nil, err
	}

	return r, nil
}

func (r *DekanatRepository) Close() error {
	if r.db == nil {
		return nil
	}
	return r.db.Close()
}

// connect opens a new connection pool unless there is one, and checks that the DB answers.
func (r *DekanatRepository) connect(ctx context.Context) error {
	if r.db != nil {
		return nil
	}

	db, err := sql.Open("firebirdsql", r.dsn)
	if err != nil {
		return err
	}

	err = db.PingContext(ctx)
	if err != nil {
		_ = db.Close()
		return err
	}

	r.db = db
	return nil
}

// disconnect drops the connection pool, so the next attempt opens a new TCP connection.
func (r *DekanatRepository) disconnect() {
	if r.db != nil {
		_ = r.db.Close()
		r.db = nil
	}
}

// withRetry runs fn on a connected DB. A connection error (see isConnectionError)
// is retried on a new connection up to dbAttempts times; any other error,
// e.g. an SQL error or sql.ErrNoRows, is returned at once.
func (r *DekanatRepository) withRetry(action string, fn func(ctx context.Context) error) error {
	return retryOnConnectionError(action, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), dbAttemptTimeout)
		defer cancel()

		err := r.connect(ctx)
		if err == nil {
			err = fn(ctx)
		}
		if err != nil && isConnectionError(err) {
			r.disconnect()
		}
		return err
	})
}

func retryOnConnectionError(action string, attemptFn func() error) error {
	for attempt := 1; ; attempt++ {
		err := attemptFn()
		if err == nil || !isConnectionError(err) || attempt >= dbAttempts {
			return err
		}

		delay := time.Duration(attempt) * dbRetryDelay
		fmt.Printf("%s: attempt %d of %d failed with connection error, retry in %s: %v\n",
			action, attempt, dbAttempts, delay, err)
		time.Sleep(delay)
	}
}

// isConnectionError reports whether err is a failure of the connection to the DB,
// not of the SQL itself: only such errors are worth retrying on a new connection.
func isConnectionError(err error) bool {
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		return false
	}

	if errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	// in case the driver formats a network error into its own message instead of wrapping it
	message := err.Error()
	return strings.Contains(message, "connection reset by peer") || strings.Contains(message, "broken pipe")
}

func (r *DekanatRepository) GetTeacherWithActiveLesson() *TeacherWithActiveLesson {
	record := &TeacherWithActiveLesson{
		IsCustomGroup: false,
	}

	err := r.withRetry("fetch teacher with active lesson", func(ctx context.Context) error {
		return r.db.QueryRowContext(ctx, `
		SELECT FIRST 1
			T_PRJURN.ID,
			T_PRJURN.DATEZAN,
			T_PD_CMS.ID,
			T_PD_CMS.GRP_ID,
			TRIM(TRAILING FROM TSTGRP.FNAME) AS NAME,
			TPR_COLL.PREDMET,
    		T_PRJURN.HALF,
			T_PRJURN.ID_TEACH,
			TEACHERS_COLL.LN,
			TEACHERS_COLL.FN,
			TEACHERS_COLL.PN,
			(SELECT RES FROM DESHIFR(TSEC.STR1, ?) ) AS "Login",
			(SELECT RES FROM DESHIFR(TSEC.STR2, ?) )AS "Password"
		FROM T_PRJURN
		INNER JOIN T_PD_CMS ON T_PD_CMS.ID = T_PRJURN.NUM_PREDM
		INNER JOIN TPR_COLL ON T_PD_CMS.PREDM_ID = TPR_COLL.ID
		INNER JOIN TSTGRP ON T_PD_CMS.GRP_ID = TSTGRP.ID
		INNER JOIN TEACHERS_COLL ON T_PRJURN.ID_TEACH = TEACHERS_COLL.ID
		INNER JOIN TSEC ON T_PRJURN.ID_TEACH = TSEC.TID
		WHERE T_PRJURN.BLOCKED = 0
		  AND T_PRJURN.FSTATUS = 1
		  AND T_PRJURN.ID_TEACH NOT IN (974)
		  AND T_PRJURN.REGDATE > DATEADD(-7 day to CAST((select 'Now' from rdb$database) as date))
		  AND T_PRJURN.ID_CG IS NULL -- не віртуальна група (не вибіркова дисципліна)
		  AND (SELECT FIRST 1 1 FROM T_EV_6 WHERE T_PD_CMS.ID = T_EV_6.XI_2) IS NULL -- семестрові (екземенаційні) бали відсутні
		ORDER BY T_PRJURN.DATEZAN DESC, T_PRJURN.ID DESC
`, r.secret, r.secret).Scan(
			&record.LessonId,
			&record.LessonDate,
			&record.DisciplineId,
			&record.GrpId,
			&record.GroupName,
			&record.DisciplineName,
			&record.Semester,
			&record.TeacherId,
			&record.Ln,
			&record.Fn,
			&record.Pn,
			&record.Login,
			&record.Password,
		)
	})

	if err != nil {
		fmt.Println("failed to fetch teacher with active lesson in regular group", err)
		return nil
	}

	return trimInTeacherWithActiveLesson(record)
}

func (r *DekanatRepository) GetTeacherWithActiveLessonInCustomGroup() *TeacherWithActiveLesson {
	record := &TeacherWithActiveLesson{
		IsCustomGroup: true,
	}

	err := r.withRetry("fetch teacher with active lesson in custom group", func(ctx context.Context) error {
		return r.db.QueryRowContext(ctx, `
		SELECT FIRST 1
			T_PRJURN.ID_ZANCG,
			T_PRJURN.DATEZAN,
			0, -- there is no discipline id in custom group
			T_PRJURN.ID_CG,
			TRIM(TRAILING FROM T_CG.FNAME) AS NAME,
			TPR_COLL.PREDMET,
			T_PRJURN.HALF,
			T_PRJURN.ID_TEACH,
			TEACHERS_COLL.LN,
			TEACHERS_COLL.FN,
			TEACHERS_COLL.PN,
			(SELECT RES FROM DESHIFR(TSEC.STR1, ?) ) AS "login",
			(SELECT RES FROM DESHIFR(TSEC.STR2, ?) )AS "password"
		FROM T_PRJURN
		INNER JOIN T_PD_CMS ON T_PD_CMS.ID = T_PRJURN.NUM_PREDM
		INNER JOIN TPR_COLL ON T_PD_CMS.PREDM_ID = TPR_COLL.ID
		INNER JOIN TSTGRP ON T_PD_CMS.GRP_ID = TSTGRP.ID
		INNER JOIN TEACHERS_COLL ON T_PRJURN.ID_TEACH = TEACHERS_COLL.ID
		INNER JOIN TSEC ON T_PRJURN.ID_TEACH = TSEC.TID
		INNER JOIN T_CG ON T_PRJURN.ID_CG = T_CG.ID
		WHERE T_PRJURN.BLOCKED = 0
		  AND T_PRJURN.FSTATUS = 1
		  AND T_PRJURN.REGDATE > DATEADD(-7 day to CAST((select 'Now' from rdb$database) as date))
		  AND T_PRJURN.ID_CG IS NOT NULL -- НЕ віртуальна група
		  AND (SELECT FIRST 1 1 FROM T_EV_6 WHERE T_PD_CMS.ID = T_EV_6.XI_2) IS NULL -- семестрові (екземенаційні) бали відсутні
		ORDER BY T_PRJURN.DATEZAN DESC, T_PRJURN.ID DESC

`, r.secret, r.secret).Scan(
			&record.LessonId,
			&record.LessonDate,
			&record.DisciplineId,
			&record.GrpId,
			&record.GroupName,
			&record.DisciplineName,
			&record.Semester,
			&record.TeacherId,
			&record.Ln,
			&record.Fn,
			&record.Pn,
			&record.Login,
			&record.Password,
		)
	})

	if err != nil {
		fmt.Println("failed to fetch teacher with active lesson in custom group", err)
		return nil
	}

	return trimInTeacherWithActiveLesson(record)
}

func trimInTeacherWithActiveLesson(record *TeacherWithActiveLesson) *TeacherWithActiveLesson {
	record.GroupName = strings.Trim(record.GroupName, " ")
	record.DisciplineName = strings.Trim(record.DisciplineName, " ")
	record.Ln = strings.Trim(record.Ln, " ")
	record.Fn = strings.Trim(record.Fn, " ")
	record.Pn = strings.Trim(record.Pn, " ")
	return record
}
