package gormlike

import (
	"fmt"
	"reflect"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

const tagName = "gormlike"

func likeCastType(dialect string) string {
	switch strings.ToLower(dialect) {
	case "mysql", "mariadb":
		return "CHAR"
	default:
		return "VARCHAR"
	}
}

func isStringDataType(value string) bool {
	lowerValue := strings.ToLower(strings.TrimSpace(value))

	switch {
	case lowerValue == "string":
		return true
	case strings.HasPrefix(lowerValue, "varchar"):
		return true
	case strings.HasPrefix(lowerValue, "char"):
		return true
	case strings.HasPrefix(lowerValue, "nvarchar"):
		return true
	case strings.HasPrefix(lowerValue, "nchar"):
		return true
	case strings.HasPrefix(lowerValue, "text"):
		return true
	case strings.HasSuffix(lowerValue, "text"):
		return true
	default:
		return false
	}
}

func isStringField(field *schema.Field) bool {
	if field == nil {
		return false
	}

	if field.DataType == schema.String || field.GORMDataType == schema.String {
		return true
	}

	if isStringDataType(string(field.DataType)) || isStringDataType(string(field.GORMDataType)) {
		return true
	}

	fieldType := field.FieldType
	if fieldType == nil {
		return false
	}

	for fieldType.Kind() == reflect.Ptr {
		fieldType = fieldType.Elem()
	}

	return fieldType.Kind() == reflect.String
}

func likeCondition(dialect, column string, field *schema.Field) string {
	if isStringField(field) {
		return fmt.Sprintf("%s LIKE ?", column)
	}

	return fmt.Sprintf("CAST(%s as %s) LIKE ?", column, likeCastType(dialect))
}

//nolint:gocognit,cyclop // is a complex, recursive function
func (d *gormLike) replaceExpressions(db *gorm.DB, expressions []clause.Expression) []clause.Expression {
	for index, cond := range expressions {
		switch cond := cond.(type) {
		case clause.AndConditions:
			// Recursively go through the expressions of AndConditions
			cond.Exprs = d.replaceExpressions(db, cond.Exprs)
			expressions[index] = cond
		case clause.OrConditions:
			// Recursively go through the expressions of OrConditions
			cond.Exprs = d.replaceExpressions(db, cond.Exprs)
			expressions[index] = cond
		case clause.Eq:
			column, columnOk := cond.Column.(clause.Column)
			if !columnOk {
				continue
			}

			// Get the `gormlike` value
			var tagValue string
			var dbField *schema.Field
			if field, ok := db.Statement.Schema.FieldsByDBName[column.Name]; ok {
				dbField = field
				tagValue = dbField.Tag.Get(tagName)
			}

			// If the user has explicitly set this to false, ignore this field
			if tagValue == "false" {
				continue
			}

			// If tags are required and the tag is not true, ignore this field
			if d.conditionalTag && tagValue != "true" {
				continue
			}

			value, columnOk := cond.Value.(string)
			if !columnOk {
				continue
			}

			// If there are no % AND there aren't only replaceable characters, just skip it because it's a normal query
			if !strings.Contains(value, "%") && (d.replaceCharacter == "" || !strings.Contains(value, d.replaceCharacter)) {
				continue
			}

			condition := likeCondition(db.Dialector.Name(), column.Name, dbField)

			if d.replaceCharacter != "" {
				value = strings.ReplaceAll(value, d.replaceCharacter, "%")
			}

			expressions[index] = db.Session(&gorm.Session{NewDB: true}).Where(condition, value).Statement.Clauses["WHERE"].Expression
		case clause.IN:
			column, columnOk := cond.Column.(clause.Column)
			if !columnOk {
				continue
			}

			// Get the `gormlike` value
			var tagValue string
			var dbField *schema.Field
			if field, ok := db.Statement.Schema.FieldsByDBName[column.Name]; ok {
				dbField = field
				tagValue = dbField.Tag.Get(tagName)
			}

			// If the user has explicitly set this to false, ignore this field
			if tagValue == "false" {
				continue
			}

			// If tags are required and the tag is not true, ignore this field
			if d.conditionalTag && tagValue != "true" {
				continue
			}

			var likeCounter int

			query := db.Session(&gorm.Session{NewDB: true})

			for _, value := range cond.Values {
				value, valueOk := value.(string)
				if !valueOk {
					continue
				}

				condition := fmt.Sprintf("%s = ?", column.Name)

				// If there are no % AND there aren't only replaceable characters, just skip it because it's a normal query
				if strings.Contains(value, "%") || (d.replaceCharacter != "" && strings.Contains(value, d.replaceCharacter)) {
					condition = likeCondition(db.Dialector.Name(), column.Name, dbField)

					if d.replaceCharacter != "" {
						value = strings.ReplaceAll(value, d.replaceCharacter, "%")
					}

					likeCounter++
				}

				query = query.Or(condition, value)
			}

			// Don't alter the query if it isn't necessary
			if likeCounter == 0 {
				continue
			}

			whereExpression, ok := query.Statement.Clauses["WHERE"].Expression.(clause.Where)

			if ok {
				expressions[index] = whereExpression
			}

			// This feels a bit like a dirty hack
			// but otherwise the generated query would not be correct in case of an AND condition between multiple OR conditions
			// e.g. without this -> x = .. OR x = .. AND y = .. OR y = .. (no brackets around the OR conditions mess up the query)
			// e.g. with this -> (x = .. OR x = ..) AND (y = .. OR y = ..)
			if len(whereExpression.Exprs) > 1 {
				var newExpression clause.OrConditions
				newExpression.Exprs = whereExpression.Exprs

				expressions[index] = newExpression
			}
		}
	}

	return expressions
}

func (d *gormLike) queryCallback(db *gorm.DB) {
	// If we only want to like queries that are explicitly set to true, we back out early if anything's amiss
	settingValue, settingOk := db.Get(tagName)
	if d.conditionalSetting && !settingOk {
		return
	}

	if settingOk {
		if boolValue, _ := settingValue.(bool); !boolValue {
			return
		}
	}

	exp, settingOk := db.Statement.Clauses["WHERE"].Expression.(clause.Where)
	if !settingOk {
		return
	}

	exp.Exprs = d.replaceExpressions(db, exp.Exprs)
}
