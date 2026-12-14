MATCH (qd) WHERE id(qd) IN $startIds
MATCH (zd) WHERE id(zd) IN $endIds
MATCH path = (qd)-[*%s]->(zd)
WHERE NONE(n IN nodes(path) WHERE size([x IN nodes(path) WHERE x = n]) > 1)
RETURN path
ORDER BY length(path) ASC
LIMIT $limit
